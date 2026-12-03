package aws

import (
	"context"
	"errors"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/dcorbell/s3m/internal/awstest"
)

// checkS3 answers ListObjectsV2 and ListBuckets with fixed results.
type checkS3 struct {
	S3API
	err      error
	out      *s3.ListObjectsV2Output
	lists    []*s3.ListObjectsV2Input
	buckets  []*s3.ListBucketsInput
	listOpts []func(*s3.Options)
}

func (m *checkS3) ListObjectsV2(_ context.Context, p *s3.ListObjectsV2Input, o ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	m.lists = append(m.lists, p)
	m.listOpts = append(m.listOpts, o...)
	if m.err != nil {
		return nil, m.err
	}
	if m.out != nil {
		return m.out, nil
	}
	return &s3.ListObjectsV2Output{}, nil
}

func (m *checkS3) ListBuckets(_ context.Context, p *s3.ListBucketsInput, _ ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	m.buckets = append(m.buckets, p)
	if m.err != nil {
		return nil, m.err
	}
	return &s3.ListBucketsOutput{}, nil
}

func TestCheckListSendsOneURLEncodedListWithMaxKeys(t *testing.T) {
	s3m := &checkS3{out: &s3.ListObjectsV2Output{EncodingType: s3types.EncodingTypeUrl, Contents: []s3types.Object{{Key: sdkaws.String("a%2Fb%1B.txt")}}}}
	c := &Client{S3: s3m}
	allowed, known, file, err := c.CheckList(context.Background(), "bucket", "a/", "eu-west-1", 1)
	if err != nil || !allowed || !known {
		t.Fatalf("got %v %v %v", allowed, known, err)
	}
	if len(s3m.lists) != 1 {
		t.Fatalf("sent %d lists, want 1", len(s3m.lists))
	}
	in := s3m.lists[0]
	if in.EncodingType != s3types.EncodingTypeUrl || sdkaws.ToInt32(in.MaxKeys) != 1 || sdkaws.ToString(in.Prefix) != "a/" || sdkaws.ToString(in.Delimiter) != "/" {
		t.Fatalf("list input = %+v", in)
	}
	if file != "a/b\x1b.txt" {
		t.Fatalf("file = %q, want the decoded key", file)
	}
	assertProbeOptions(t, s3m.listOpts)
}

func TestCheckListClassifiesDenialAndFailure(t *testing.T) {
	c := &Client{S3: &checkS3{err: awstest.Err("S3", "ListObjectsV2", 403, "AccessDenied", "AccessDenied")}}
	allowed, known, _, err := c.CheckList(context.Background(), "bucket", "", "eu-west-1", 1)
	if allowed || !known || err != nil {
		t.Fatalf("denied: got %v %v %v", allowed, known, err)
	}
	c = &Client{S3: &checkS3{err: awstest.Err("S3", "ListObjectsV2", 500, "InternalError", "InternalError")}}
	_, known, _, err = c.CheckList(context.Background(), "bucket", "", "eu-west-1", 1)
	if known || err == nil {
		t.Fatalf("failure must be inconclusive, got known=%v err=%v", known, err)
	}
}

func TestChecksRespectDisabledProbes(t *testing.T) {
	s3m := &checkS3{}
	c := &Client{S3: s3m}
	c.DisableProbes()
	if _, known, _, err := c.CheckList(context.Background(), "bucket", "", "", 1); known || !errors.Is(err, ErrProbesDisabled) {
		t.Fatalf("CheckList with probes off: known=%v err=%v", known, err)
	}
	if len(s3m.lists) != 0 {
		t.Fatal("a disabled check must not send a request")
	}
}

func TestCheckListBucketsAsksForOneBucket(t *testing.T) {
	s3m := &checkS3{}
	c := &Client{S3: s3m}
	allowed, known, err := c.CheckListBuckets(context.Background())
	if !allowed || !known || err != nil {
		t.Fatalf("got %v %v %v", allowed, known, err)
	}
	if len(s3m.buckets) != 1 || sdkaws.ToInt32(s3m.buckets[0].MaxBuckets) != 1 {
		t.Fatalf("ListBuckets inputs = %+v", s3m.buckets)
	}
	c = &Client{S3: &checkS3{err: awstest.Err("S3", "ListBuckets", 403, "AccessDenied", "AccessDenied")}}
	if allowed, known, err := c.CheckListBuckets(context.Background()); allowed || !known || err != nil {
		t.Fatalf("denied: got %v %v %v", allowed, known, err)
	}
}
