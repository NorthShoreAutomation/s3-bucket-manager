package aws

import (
	"context"
	"net/http"
	"regexp"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// probeS3 records every probe request and answers with a fixed error.
type probeS3 struct {
	S3API
	err     error
	heads   []*s3.HeadObjectInput
	puts    []*s3.PutObjectInput
	deletes []*s3.DeleteObjectInput
	opts    []func(*s3.Options)
}

func (m *probeS3) HeadObject(_ context.Context, p *s3.HeadObjectInput, o ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	m.heads = append(m.heads, p)
	m.opts = append(m.opts, o...)
	if m.err != nil {
		return nil, m.err
	}
	return &s3.HeadObjectOutput{}, nil
}

func (m *probeS3) PutObject(_ context.Context, p *s3.PutObjectInput, o ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	m.puts = append(m.puts, p)
	m.opts = append(m.opts, o...)
	if m.err != nil {
		return nil, m.err
	}
	return &s3.PutObjectOutput{}, nil
}

func (m *probeS3) DeleteObject(_ context.Context, p *s3.DeleteObjectInput, o ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	m.deletes = append(m.deletes, p)
	m.opts = append(m.opts, o...)
	if m.err != nil {
		return nil, m.err
	}
	return &s3.DeleteObjectOutput{}, nil
}

// statusError is an S3 failure shaped like the SDK's: an operation error
// around an HTTP response error with a status code and an API error code.
func statusError(op string, status int, code string) error {
	return &smithy.OperationError{ServiceID: "S3", OperationName: op, Err: &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status, Header: http.Header{}}},
			Err:      &smithy.GenericAPIError{Code: code, Message: code},
		},
	}}
}

// assertNoRetries checks that the probe options pin the region and disable retries.
func assertProbeOptions(t *testing.T, opts []func(*s3.Options)) {
	t.Helper()
	if len(opts) == 0 {
		t.Fatal("probe sent no request options")
	}
	o := s3.Options{}
	for _, fn := range opts {
		fn(&o)
	}
	if o.Region != "eu-west-1" {
		t.Fatalf("region = %q, want eu-west-1", o.Region)
	}
	if _, ok := o.Retryer.(sdkaws.NopRetryer); !ok {
		t.Fatalf("retryer = %T, want aws.NopRetryer", o.Retryer)
	}
}

func TestProbeDownloadSendsOneHeadObject(t *testing.T) {
	m := &probeS3{}
	c := &Client{S3: m}
	allowed, known, err := c.ProbeDownload(context.Background(), "bucket", "docs/report.pdf", "eu-west-1")
	if err != nil || !allowed || !known {
		t.Fatalf("got allowed=%v known=%v err=%v", allowed, known, err)
	}
	if len(m.heads) != 1 || len(m.puts) != 0 || len(m.deletes) != 0 {
		t.Fatalf("requests: %d head, %d put, %d delete", len(m.heads), len(m.puts), len(m.deletes))
	}
	if h := m.heads[0]; sdkaws.ToString(h.Bucket) != "bucket" || sdkaws.ToString(h.Key) != "docs/report.pdf" {
		t.Fatalf("head = %s/%s", sdkaws.ToString(h.Bucket), sdkaws.ToString(h.Key))
	}
	assertProbeOptions(t, m.opts)
}

func TestProbeUploadTargetsARandomKeyWithAnImpossibleETag(t *testing.T) {
	m := &probeS3{err: statusError("PutObject", 404, "NoSuchKey")}
	c := &Client{S3: m}
	allowed, known, err := c.ProbeUpload(context.Background(), "bucket", "docs/", "eu-west-1")
	if err != nil || !allowed || !known {
		t.Fatalf("got allowed=%v known=%v err=%v", allowed, known, err)
	}
	if _, _, err := c.ProbeUpload(context.Background(), "bucket", "docs/", "eu-west-1"); err != nil {
		t.Fatal(err)
	}
	if len(m.puts) != 2 || len(m.heads) != 0 || len(m.deletes) != 0 {
		t.Fatalf("requests: %d head, %d put, %d delete", len(m.heads), len(m.puts), len(m.deletes))
	}
	p := m.puts[0]
	if !probeKey.MatchString(sdkaws.ToString(p.Key)) {
		t.Fatalf("probe key %q does not match %s", sdkaws.ToString(p.Key), probeKey)
	}
	if sdkaws.ToString(p.Key) == sdkaws.ToString(m.puts[1].Key) {
		t.Fatal("probe keys must be random")
	}
	if sdkaws.ToString(p.IfMatch) != "00000000000000000000000000000000" {
		t.Fatalf("If-Match = %q, want the impossible ETag", sdkaws.ToString(p.IfMatch))
	}
	if p.IfNoneMatch != nil {
		t.Fatalf("upload probe must never send If-None-Match, got %q", sdkaws.ToString(p.IfNoneMatch))
	}
	if p.Body != nil {
		t.Fatal("upload probe must not send a body")
	}
	if p.ContentLength == nil || *p.ContentLength != 0 {
		t.Fatalf("Content-Length = %v, want 0", p.ContentLength)
	}
	if sdkaws.ToString(p.Bucket) != "bucket" {
		t.Fatalf("bucket = %s", sdkaws.ToString(p.Bucket))
	}
	assertProbeOptions(t, m.opts)
}

var probeKey = regexp.MustCompile(`^docs/\.s3m-probe-[0-9a-f]{16}$`)

func TestProbeDeleteTargetsARandomKeyWithAnImpossibleETag(t *testing.T) {
	m := &probeS3{err: statusError("DeleteObject", 404, "NoSuchKey")}
	c := &Client{S3: m}
	allowed, known, err := c.ProbeDelete(context.Background(), "bucket", "docs/", "eu-west-1")
	if err != nil || !allowed || !known {
		t.Fatalf("got allowed=%v known=%v err=%v", allowed, known, err)
	}
	if _, _, err := c.ProbeDelete(context.Background(), "bucket", "docs/", "eu-west-1"); err != nil {
		t.Fatal(err)
	}
	if len(m.deletes) != 2 || len(m.heads) != 0 || len(m.puts) != 0 {
		t.Fatalf("requests: %d head, %d put, %d delete", len(m.heads), len(m.puts), len(m.deletes))
	}
	first, second := m.deletes[0], m.deletes[1]
	if !probeKey.MatchString(sdkaws.ToString(first.Key)) {
		t.Fatalf("probe key %q does not match %s", sdkaws.ToString(first.Key), probeKey)
	}
	if sdkaws.ToString(first.Key) == sdkaws.ToString(second.Key) {
		t.Fatal("probe keys must be random")
	}
	if sdkaws.ToString(first.IfMatch) != "00000000000000000000000000000000" {
		t.Fatalf("If-Match = %q", sdkaws.ToString(first.IfMatch))
	}
	if first.VersionId != nil {
		t.Fatal("delete probe must not name a version")
	}
	assertProbeOptions(t, m.opts)
}

func TestProbeClassification(t *testing.T) {
	denied := statusError("X", 403, "AccessDenied")
	forbidden := statusError("X", 403, "Forbidden")
	expired := statusError("X", 403, "ExpiredToken")
	cases := []struct {
		name           string
		probe          string
		err            error
		allowed, known bool
	}{
		{"download 200", "download", nil, true, true},
		{"download 403", "download", forbidden, false, true},
		{"download denied", "download", denied, false, true},
		{"download 404", "download", statusError("HeadObject", 404, "NotFound"), false, false},
		{"download expired", "download", expired, false, false},
		{"upload 412", "upload", statusError("PutObject", 412, "PreconditionFailed"), true, true},
		{"upload NoSuchKey", "upload", statusError("PutObject", 404, "NoSuchKey"), true, true},
		{"upload 404", "upload", statusError("PutObject", 404, ""), true, true},
		{"upload 403", "upload", denied, false, true},
		{"upload Forbidden", "upload", forbidden, false, true},
		{"upload NoSuchBucket", "upload", statusError("PutObject", 404, "NoSuchBucket"), false, false},
		{"upload 500", "upload", statusError("PutObject", 500, "InternalError"), false, false},
		{"upload expired", "upload", expired, false, false},
		{"delete NoSuchKey", "delete", statusError("DeleteObject", 404, "NoSuchKey"), true, true},
		{"delete 404", "delete", statusError("DeleteObject", 404, ""), true, true},
		{"delete 412", "delete", statusError("DeleteObject", 412, "PreconditionFailed"), true, true},
		{"delete 204 is an anomaly", "delete", nil, false, false},
		{"delete 403", "delete", denied, false, true},
		{"delete NoSuchBucket", "delete", statusError("DeleteObject", 404, "NoSuchBucket"), false, false},
		{"delete expired", "delete", expired, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{S3: &probeS3{err: tc.err}}
			ctx := context.Background()
			var allowed, known bool
			var err error
			switch tc.probe {
			case "download":
				allowed, known, err = c.ProbeDownload(ctx, "b", "k", "")
			case "upload":
				allowed, known, err = c.ProbeUpload(ctx, "b", "", "")
			case "delete":
				allowed, known, err = c.ProbeDelete(ctx, "b", "", "")
			}
			if allowed != tc.allowed || known != tc.known {
				t.Fatalf("allowed=%v known=%v, want %v %v (err %v)", allowed, known, tc.allowed, tc.known, err)
			}
			if known && err != nil {
				t.Fatalf("known result returned error %v", err)
			}
			if !known && err == nil && tc.err != nil {
				t.Fatal("unknown result must return the cause")
			}
		})
	}
}

func TestProbeUploadNeverUsesTheUploader(t *testing.T) {
	m := &probeS3{err: statusError("PutObject", 404, "NoSuchKey")}
	c := &Client{S3: m}
	if _, _, err := c.ProbeUpload(context.Background(), "b", "", ""); err != nil {
		t.Fatal(err)
	}
	// probeS3 does not implement CreateMultipartUpload: a multipart path would panic.
	if len(m.puts) != 1 {
		t.Fatalf("puts = %d", len(m.puts))
	}
}
