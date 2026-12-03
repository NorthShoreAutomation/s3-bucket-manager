package aws

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Side-effect-free capability probes, verified live on 2026-12-02 against
// versioned and unversioned buckets with read-only, write-only and full keys.
// Each sends exactly one request, with retries disabled, and reports:
//
//   - allowed, known=true: the credentials may perform the action;
//   - !allowed, known=true: the request was denied;
//   - known=false: the answer was inconclusive; err holds the cause.
//
// err is nil whenever known is true. No probe can create, overwrite or delete
// an object, or leave a delete marker.

// ErrProbesDisabled is returned, without sending a request, when probes are
// off for this session: by --no-probe, because a custom S3 endpoint is
// configured, or after an anomaly.
var ErrProbesDisabled = errors.New("access probes are disabled for this session")

// ErrProbeAnomaly means a write-type probe succeeded. S3 never lets a
// conditional request with the impossible ETag succeed, so the server did not
// honour If-Match and the probe may have written. s3m removes what it may
// have written, reports the capability as unknown and disables probes for
// the rest of the session.
var ErrProbeAnomaly = errors.New("the server did not honour If-Match; probes are disabled for this session")

// DisableProbes turns probes off for the rest of the session.
func (c *Client) DisableProbes() { c.probesOff.Store(true) }

// ProbesEnabled reports whether probes may be sent.
func (c *Client) ProbesEnabled() bool { return !c.probesOff.Load() }

// customEndpointConfigured reports whether S3 requests go to a custom
// endpoint (an S3-compatible server), where conditional requests may not be
// honoured. getenv is os.Getenv outside tests.
func customEndpointConfigured(cfg aws.Config, getenv func(string) string) bool {
	return getenv("AWS_ENDPOINT_URL") != "" || getenv("AWS_ENDPOINT_URL_S3") != "" ||
		aws.ToString(cfg.BaseEndpoint) != ""
}

// probeCleanupTimeout bounds the cleanup after an anomaly; it runs even if
// the probe's context was cancelled.
const probeCleanupTimeout = 30 * time.Second

// probeAnomaly disables probes and returns ErrProbeAnomaly, joined with a
// cleanup failure if there was one.
func (c *Client) probeAnomaly(what string, cleanupErr error) (allowed, known bool, err error) {
	c.DisableProbes()
	err = fmt.Errorf("%s probe succeeded: %w", what, ErrProbeAnomaly)
	if cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("could not remove the probe key: %w", cleanupErr))
	}
	return false, false, err
}

// removeProbeVersion deletes key (a specific version when versionID is set)
// with an unconditional DeleteObject. Only probe keys, which s3m generated at
// random, are ever passed here.
func (c *Client) removeProbeVersion(ctx context.Context, bucket, key string, versionID *string, region string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeCleanupTimeout)
	defer cancel()
	_, err := c.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: versionID}, probeOptions(region))
	return err
}

// probeImpossibleETag never matches a real object, so a conditional delete
// with it cannot remove anything.
const probeImpossibleETag = "00000000000000000000000000000000"

// probeOptions pins the bucket region and disables retries, so a probe is
// always a single request.
func probeOptions(region string) func(*s3.Options) {
	return func(o *s3.Options) {
		withBucketRegion(region)(o)
		o.Retryer = aws.NopRetryer{}
	}
}

// ProbeDownload checks s3:GetObject with HeadObject on a key the caller has
// just listed. 200 means allowed; 403 means denied.
func (c *Client) ProbeDownload(ctx context.Context, bucket, key, region string) (allowed, known bool, err error) {
	if !c.ProbesEnabled() {
		return false, false, ErrProbesDisabled
	}
	_, err = c.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, probeOptions(region))
	if err == nil {
		return true, true, nil
	}
	if Explain(err).Kind == KindDenied {
		return false, true, nil
	}
	return false, false, err
}

// ProbeUpload checks s3:PutObject with an empty PutObject carrying an
// If-Match ETag that cannot match, on a random key under prefix that does not
// exist. If-Match never creates an object: S3 answers NoSuchKey/404 or 412
// (allowed) or 403 (denied), and nothing is written. It is a plain PutObject,
// never the multipart uploader, and never sends If-None-Match.
//
// S3 needs read permission to evaluate If-Match, so a write-only key (PutObject
// without GetObject) is also denied. Callers must only probe when Download is
// known to be allowed, and otherwise leave Upload unknown. For the same
// reason a 403 is a write denial only where reads were confirmed by a
// request: a policy that denies reads but allows writes also gets a 403.
//
// A success means the server ignored If-Match and stored an empty object: the
// probe deletes it at once (by version when one is returned) and returns
// ErrProbeAnomaly with an unknown result.
func (c *Client) ProbeUpload(ctx context.Context, bucket, prefix, region string) (allowed, known bool, err error) {
	if !c.ProbesEnabled() {
		return false, false, ErrProbesDisabled
	}
	key, err := ProbeKey(prefix)
	if err != nil {
		return false, false, err
	}
	out, err := c.S3.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		IfMatch:       aws.String(probeImpossibleETag),
		ContentLength: aws.Int64(0),
	}, probeOptions(region))
	if err == nil {
		var version *string
		if out != nil {
			version = out.VersionId
		}
		return c.probeAnomaly("upload", c.removeProbeVersion(ctx, bucket, key, version, region))
	}
	return classifyMissingKeyProbe(err)
}

// ProbeDelete checks s3:DeleteObject with a conditional DeleteObject on a
// random key under prefix that does not exist, with an If-Match ETag that
// cannot match. S3 answers NoSuchKey/404/412 (allowed) or 403 (denied) and
// creates no delete marker, even on a versioned bucket.
//
// A success means the server ignored If-Match: if it reports a delete marker,
// the probe removes that marker version, and it returns ErrProbeAnomaly with
// an unknown result.
func (c *Client) ProbeDelete(ctx context.Context, bucket, prefix, region string) (allowed, known bool, err error) {
	if !c.ProbesEnabled() {
		return false, false, ErrProbesDisabled
	}
	key, err := ProbeKey(prefix)
	if err != nil {
		return false, false, err
	}
	out, err := c.S3.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:  aws.String(bucket),
		Key:     aws.String(key),
		IfMatch: aws.String(probeImpossibleETag),
	}, probeOptions(region))
	if err == nil {
		var cleanupErr error
		if out != nil && aws.ToBool(out.DeleteMarker) && aws.ToString(out.VersionId) != "" {
			cleanupErr = c.removeProbeVersion(ctx, bucket, key, out.VersionId, region)
		}
		return c.probeAnomaly("delete", cleanupErr)
	}
	return classifyMissingKeyProbe(err)
}

// classifyMissingKeyProbe reads the failure of a conditional request on a
// random key that does not exist: NoSuchKey/404/412 mean the action is
// allowed, 403 means denied, anything else is inconclusive. A success is an
// anomaly, handled by the callers.
func classifyMissingKeyProbe(err error) (allowed, known bool, _ error) {
	switch Explain(err).Kind {
	case KindDenied:
		return false, true, nil
	case KindPrecondition, KindNotFound:
		return true, true, nil
	}
	return false, false, err
}

// ProbeKey returns a random key under prefix for the upload and delete
// probes: <prefix>.s3m-probe-<16 hex digits>.
func ProbeKey(prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + ".s3m-probe-" + hex.EncodeToString(b[:]), nil
}

// CheckList checks s3:ListBucket in bucket under prefix with one
// ListObjectsV2 request of at most maxKeys keys (URL-encoded, with "/" as the
// delimiter). It also returns the first file listed, which the Download probe
// can use. It is read-only, and like the probes it sends nothing while probes
// are disabled.
func (c *Client) CheckList(ctx context.Context, bucket, prefix, region string, maxKeys int32) (allowed, known bool, file string, err error) {
	if !c.ProbesEnabled() {
		return false, false, "", ErrProbesDisabled
	}
	out, err := c.listObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:    aws.String(bucket),
		Prefix:    aws.String(prefix),
		Delimiter: aws.String("/"),
		MaxKeys:   aws.Int32(maxKeys),
	}, probeOptions(region))
	if err != nil {
		if Explain(err).Kind == KindDenied {
			return false, true, "", nil
		}
		return false, false, "", err
	}
	for _, obj := range out.Contents {
		if key := aws.ToString(obj.Key); key != "" && key != prefix {
			return true, true, key, nil
		}
	}
	return true, true, "", nil
}

// CheckListBuckets checks s3:ListAllMyBuckets with one ListBuckets request
// for at most one bucket. It is read-only.
func (c *Client) CheckListBuckets(ctx context.Context) (allowed, known bool, err error) {
	_, err = c.S3.ListBuckets(ctx, &s3.ListBucketsInput{MaxBuckets: aws.Int32(1)}, func(o *s3.Options) { o.Retryer = aws.NopRetryer{} })
	if err == nil {
		return true, true, nil
	}
	if Explain(err).Kind == KindDenied {
		return false, true, nil
	}
	return false, false, err
}
