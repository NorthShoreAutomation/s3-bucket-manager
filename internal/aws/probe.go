package aws

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"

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

// probeImpossibleETag never matches a real object, so a conditional delete
// with it cannot remove anything.
const probeImpossibleETag = "00000000000000000000000000000000"

// probeOptions pins the bucket region and disables retries, so a probe is
// always a single request.
func probeOptions(region string) func(*s3.Options) {
	return func(o *s3.Options) {
		if region != "" {
			o.Region = region
		}
		o.Retryer = aws.NopRetryer{}
	}
}

// ProbeDownload checks s3:GetObject with HeadObject on a key the caller has
// just listed. 200 means allowed; 403 means denied.
func (c *Client) ProbeDownload(ctx context.Context, bucket, key, region string) (allowed, known bool, err error) {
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
// known to be allowed, and otherwise leave Upload unknown.
func (c *Client) ProbeUpload(ctx context.Context, bucket, prefix, region string) (allowed, known bool, err error) {
	key, err := ProbeKey(prefix)
	if err != nil {
		return false, false, err
	}
	_, err = c.S3.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		IfMatch:       aws.String(probeImpossibleETag),
		ContentLength: aws.Int64(0),
	}, probeOptions(region))
	return classifyMissingKeyProbe(err)
}

// ProbeDelete checks s3:DeleteObject with a conditional DeleteObject on a
// random key under prefix that does not exist, with an If-Match ETag that
// cannot match. S3 answers NoSuchKey/404/412 (allowed) or 403 (denied) and
// creates no delete marker, even on a versioned bucket.
func (c *Client) ProbeDelete(ctx context.Context, bucket, prefix, region string) (allowed, known bool, err error) {
	key, err := ProbeKey(prefix)
	if err != nil {
		return false, false, err
	}
	_, err = c.S3.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:  aws.String(bucket),
		Key:     aws.String(key),
		IfMatch: aws.String(probeImpossibleETag),
	}, probeOptions(region))
	return classifyMissingKeyProbe(err)
}

// classifyMissingKeyProbe reads the answer to a conditional request on a
// random key that does not exist: NoSuchKey/404/412 mean the action is
// allowed, 403 means denied, anything else is inconclusive.
func classifyMissingKeyProbe(err error) (allowed, known bool, _ error) {
	if err == nil {
		return true, true, nil
	}
	f := Explain(err)
	switch {
	case f.Kind == KindDenied:
		return false, true, nil
	case f.Kind == KindPrecondition, f.Code == "NoSuchKey":
		return true, true, nil
	case f.Code == "" && httpStatus(err) == http.StatusNotFound:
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
