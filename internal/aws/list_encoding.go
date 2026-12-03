package aws

import (
	"context"
	"fmt"
	"net/url"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3 returns listings as XML, and XML 1.0 cannot carry most control
// characters. Without encoding-type=url a key holding ESC or BEL makes the
// whole response unreadable ("deserialization failed"), so its folder can't
// be listed or emptied. Every listing therefore asks for URL encoding and
// decodes the fields S3 encodes: Key, Prefix, CommonPrefixes, Delimiter,
// StartAfter and the key markers. Continuation tokens and version IDs are
// not encoded. Fields are decoded only when the response says it is encoded
// (EncodingType url): an S3-compatible server that ignores the parameter
// sends raw keys, and decoding those would turn "a+b" into "a b" (another
// object, which DeletePrefix would then delete) or fail on "100%".

// listObjectsV2 is ListObjectsV2 with URL-encoded keys, decoded.
func (c *Client) listObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	in.EncodingType = s3types.EncodingTypeUrl
	out, err := c.S3.ListObjectsV2(ctx, in, optFns...)
	if err != nil {
		return nil, err
	}
	if err := decodeListObjectsV2(out); err != nil {
		return nil, err
	}
	return out, nil
}

// listObjectVersions is ListObjectVersions with URL-encoded keys, decoded.
func (c *Client) listObjectVersions(ctx context.Context, in *s3.ListObjectVersionsInput, optFns ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error) {
	in.EncodingType = s3types.EncodingTypeUrl
	out, err := c.S3.ListObjectVersions(ctx, in, optFns...)
	if err != nil {
		return nil, err
	}
	if err := decodeListObjectVersions(out); err != nil {
		return nil, err
	}
	return out, nil
}

// listDecoder decodes URL-encoded fields in place, keeping the first error.
type listDecoder struct{ err error }

func (d *listDecoder) field(p *string) {
	if p == nil || d.err != nil {
		return
	}
	// S3 encodes like a form value: a space may arrive as "+".
	v, err := url.QueryUnescape(*p)
	if err != nil {
		d.err = fmt.Errorf("could not decode a listed key: %w", err)
		return
	}
	*p = v
}

func decodeListObjectsV2(out *s3.ListObjectsV2Output) error {
	if out == nil || out.EncodingType != s3types.EncodingTypeUrl {
		return nil
	}
	var d listDecoder
	d.field(out.Prefix)
	d.field(out.Delimiter)
	d.field(out.StartAfter)
	for i := range out.Contents {
		d.field(out.Contents[i].Key)
	}
	for i := range out.CommonPrefixes {
		d.field(out.CommonPrefixes[i].Prefix)
	}
	return d.err
}

func decodeListObjectVersions(out *s3.ListObjectVersionsOutput) error {
	if out == nil || out.EncodingType != s3types.EncodingTypeUrl {
		return nil
	}
	var d listDecoder
	d.field(out.Prefix)
	d.field(out.Delimiter)
	d.field(out.KeyMarker)
	d.field(out.NextKeyMarker)
	for i := range out.Versions {
		d.field(out.Versions[i].Key)
	}
	for i := range out.DeleteMarkers {
		d.field(out.DeleteMarkers[i].Key)
	}
	for i := range out.CommonPrefixes {
		d.field(out.CommonPrefixes[i].Prefix)
	}
	return d.err
}
