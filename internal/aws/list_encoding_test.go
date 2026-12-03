package aws

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// encodedListS3 answers every listing as S3 does with encoding-type=url,
// and fails any listing that did not ask for it: without it, a key holding
// ESC or BEL is not valid XML and the SDK cannot read the response.
type encodedListS3 struct {
	S3API
	t         *testing.T
	listCalls int
	deleted   []string
}

func (f *encodedListS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.listCalls++
	if in.EncodingType != s3types.EncodingTypeUrl {
		f.t.Fatalf("ListObjectsV2 without EncodingType url: %+v", in)
	}
	return &s3.ListObjectsV2Output{
		Prefix:         in.Prefix,
		KeyCount:       aws.Int32(2),
		Contents:       []s3types.Object{{Key: aws.String("dir/evil%1B%5B2J%07+name%2B1.txt"), Size: aws.Int64(1)}},
		CommonPrefixes: []s3types.CommonPrefix{{Prefix: aws.String("dir/sub%0D%0A%2F/")}},
		Delimiter:      aws.String("%2F"),
	}, nil
}

func (f *encodedListS3) ListObjectVersions(_ context.Context, in *s3.ListObjectVersionsInput, _ ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error) {
	f.listCalls++
	if in.EncodingType != s3types.EncodingTypeUrl {
		f.t.Fatalf("ListObjectVersions without EncodingType url: %+v", in)
	}
	if in.KeyMarker != nil {
		if got := aws.ToString(in.KeyMarker); got != "next\x1bkey" {
			f.t.Fatalf("KeyMarker sent back as %q, want the decoded key", got)
		}
		return &s3.ListObjectVersionsOutput{DeleteMarkers: []s3types.DeleteMarkerEntry{{Key: aws.String("gone%07"), VersionId: aws.String("v%2")}}}, nil
	}
	return &s3.ListObjectVersionsOutput{
		IsTruncated:         aws.Bool(true),
		NextKeyMarker:       aws.String("next%1Bkey"),
		NextVersionIdMarker: aws.String("vm"),
		Versions:            []s3types.ObjectVersion{{Key: aws.String("a%1Bb"), VersionId: aws.String("v1")}},
	}, nil
}

func (f *encodedListS3) DeleteObjects(_ context.Context, in *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	for _, o := range in.Delete.Objects {
		f.deleted = append(f.deleted, aws.ToString(o.Key)+"@"+aws.ToString(o.VersionId))
	}
	return &s3.DeleteObjectsOutput{}, nil
}

func TestListContentsDecodesURLEncodedKeys(t *testing.T) {
	fake := &encodedListS3{t: t}
	c := &Client{S3: fake}
	items, err := c.ListContents(context.Background(), "b", "dir/", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	if items[0].Key != "dir/sub\r\n//" || items[0].Name != "sub\r\n//" || !items[0].IsFolder {
		t.Fatalf("folder: %+v", items[0])
	}
	if items[1].Key != "dir/evil\x1b[2J\x07 name+1.txt" || items[1].Name != "evil\x1b[2J\x07 name+1.txt" {
		t.Fatalf("file: %+v", items[1])
	}
}

func TestEveryListingAsksForURLEncoding(t *testing.T) {
	ctx := context.Background()
	fake := &encodedListS3{t: t}
	c := &Client{S3: fake}
	if _, err := c.CountObjects(ctx, "b", "dir/", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.DeletePrefix(ctx, "b", "dir/", "", nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.deleted) != 1 || fake.deleted[0] != "dir/evil\x1b[2J\x07 name+1.txt@" {
		t.Fatalf("DeletePrefix deleted %q, want the decoded key", fake.deleted)
	}
	if _, err := c.IsBucketEmpty(ctx, "b", ""); err != nil {
		t.Fatal(err)
	}
	prefixes, err := c.ListPrefixes(ctx, "b", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefixes) != 1 || prefixes[0] != "dir/sub\r\n//" {
		t.Fatalf("prefixes %q", prefixes)
	}
	fake.deleted = nil
	if err := c.EmptyBucket(ctx, "b", "", nil); err != nil {
		t.Fatal(err)
	}
	// VersionId is not URL-encoded, so "v%2" stays as sent.
	want := []string{"a\x1bb@v1", "gone\x07@v%2"}
	if len(fake.deleted) != 2 || fake.deleted[0] != want[0] || fake.deleted[1] != want[1] {
		t.Fatalf("EmptyBucket deleted %q, want %q", fake.deleted, want)
	}
	if fake.listCalls != 6 {
		t.Fatalf("listCalls = %d", fake.listCalls)
	}
}

func TestListRejectsMalformedEncoding(t *testing.T) {
	out := &s3.ListObjectsV2Output{Contents: []s3types.Object{{Key: aws.String("bad%zz")}}}
	if err := decodeListObjectsV2(out); err == nil {
		t.Fatal("malformed percent-encoding must fail")
	}
}
