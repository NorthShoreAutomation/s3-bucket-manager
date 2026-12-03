package aws

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// DeleteObject deletes a single object from a bucket.
func (c *Client) DeleteObject(ctx context.Context, bucket, key, region string) error {
	opts := withBucketRegion(region)
	_, err := c.S3.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}, opts)
	if err != nil {
		return fmt.Errorf("could not delete %q: %w", key, err)
	}
	return nil
}

// DeleteObjectKeys deletes object keys in batches of up to S3's 1,000-key limit.
func (c *Client) DeleteObjectKeys(ctx context.Context, bucket string, keys []string, region string, onProgress func(deleted int64)) (int64, error) {
	opts := withBucketRegion(region)
	var deleted int64
	for start := 0; start < len(keys); start += 1000 {
		end := min(start+1000, len(keys))
		objects := make([]s3types.ObjectIdentifier, 0, end-start)
		for _, key := range keys[start:end] {
			objects = append(objects, s3types.ObjectIdentifier{Key: aws.String(key)})
		}
		output, err := c.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &s3types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		}, opts)
		if err != nil {
			return deleted, fmt.Errorf("could not delete selected objects: %w", err)
		}
		if len(output.Errors) > 0 {
			return deleted, fmt.Errorf("could not delete %q: %s", aws.ToString(output.Errors[0].Key), aws.ToString(output.Errors[0].Message))
		}
		deleted += int64(len(objects))
		if onProgress != nil {
			onProgress(deleted)
		}
	}
	return deleted, nil
}

// CountObjects counts all objects under a given prefix (paginated, real-time).
func (c *Client) CountObjects(ctx context.Context, bucket, prefix, region string) (int64, error) {
	opts := withBucketRegion(region)
	var total int64
	var continuationToken *string
	for {
		output, err := c.listObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: continuationToken,
		}, opts)
		if err != nil {
			return 0, fmt.Errorf("could not count objects under %q: %w", prefix, err)
		}
		total += int64(aws.ToInt32(output.KeyCount))
		if !aws.ToBool(output.IsTruncated) {
			break
		}
		continuationToken = output.NextContinuationToken
	}
	return total, nil
}

// DeletePrefix deletes all objects under a prefix. Reports progress via onProgress callback.
func (c *Client) DeletePrefix(ctx context.Context, bucket, prefix, region string, onProgress func(deleted int64)) error {
	opts := withBucketRegion(region)
	var totalDeleted int64
	var continuationToken *string
	for {
		output, err := c.listObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: continuationToken,
		}, opts)
		if err != nil {
			return fmt.Errorf("could not list objects under %q: %w", prefix, err)
		}
		if len(output.Contents) == 0 {
			break
		}
		objects := make([]s3types.ObjectIdentifier, 0, len(output.Contents))
		for _, obj := range output.Contents {
			objects = append(objects, s3types.ObjectIdentifier{Key: obj.Key})
		}
		deleteOutput, err := c.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &s3types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		}, opts)
		if err != nil {
			return fmt.Errorf("could not delete objects under %q: %w", prefix, err)
		}
		if len(deleteOutput.Errors) > 0 {
			return fmt.Errorf("could not delete %q: %s", aws.ToString(deleteOutput.Errors[0].Key), aws.ToString(deleteOutput.Errors[0].Message))
		}
		totalDeleted += int64(len(objects))
		if onProgress != nil {
			onProgress(totalDeleted)
		}
		if !aws.ToBool(output.IsTruncated) {
			break
		}
		continuationToken = output.NextContinuationToken
	}
	return nil
}

// ListPrefixes returns top-level prefixes (folders) in a bucket.
func (c *Client) ListPrefixes(ctx context.Context, bucket, region string) ([]string, error) {
	opts := withBucketRegion(region)
	output, err := c.listObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:    aws.String(bucket),
		Delimiter: aws.String("/"),
	}, opts)
	if err != nil {
		return nil, fmt.Errorf("could not list prefixes in %q: %w", bucket, err)
	}

	prefixes := make([]string, 0, len(output.CommonPrefixes))
	for _, p := range output.CommonPrefixes {
		prefixes = append(prefixes, aws.ToString(p.Prefix))
	}
	return prefixes, nil
}

// CreatePrefix persists an empty folder marker object so the prefix appears in S3 listings.
func (c *Client) CreatePrefix(ctx context.Context, bucket, prefix, region string) error {
	opts := withBucketRegion(region)

	_, err := c.S3.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(prefix),
		Body:   strings.NewReader(""),
	}, opts)
	if err != nil {
		return fmt.Errorf("could not create prefix %q: %w", prefix, err)
	}
	return nil
}

// BrowseItem represents a folder or file in a bucket listing.
type BrowseItem struct {
	Name         string // display name (just the last segment, no full prefix)
	Key          string // full S3 key or prefix
	IsFolder     bool
	Size         int64
	LastModified time.Time
}

// ListContents returns folders and files at a given prefix in a bucket.
func (c *Client) ListContents(ctx context.Context, bucket, prefix, region string) ([]BrowseItem, error) {
	opts := withBucketRegion(region)

	var items []BrowseItem
	var continuationToken *string

	for {
		input := &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            aws.String(prefix),
			Delimiter:         aws.String("/"),
			ContinuationToken: continuationToken,
		}
		output, err := c.listObjectsV2(ctx, input, opts)
		if err != nil {
			return nil, fmt.Errorf("could not list contents of %q: %w", bucket, err)
		}

		// Folders (common prefixes)
		folderKeys := make(map[string]struct{}, len(output.CommonPrefixes))
		for _, cp := range output.CommonPrefixes {
			fullPrefix := aws.ToString(cp.Prefix)
			folderKeys[fullPrefix] = struct{}{}
			name := strings.TrimPrefix(fullPrefix, prefix)
			items = append(items, BrowseItem{
				Name:     name,
				Key:      fullPrefix,
				IsFolder: true,
			})
		}

		// Files (objects at this level)
		for _, obj := range output.Contents {
			key := aws.ToString(obj.Key)
			// Skip the prefix itself if it appears as an object
			if key == prefix {
				continue
			}
			// Explicit folder-marker objects can also be returned as a common
			// prefix. Render them once as folders, not again as files.
			if _, isFolderMarker := folderKeys[key]; isFolderMarker {
				continue
			}
			name := strings.TrimPrefix(key, prefix)
			items = append(items, BrowseItem{
				Name:         name,
				Key:          key,
				IsFolder:     false,
				Size:         aws.ToInt64(obj.Size),
				LastModified: aws.ToTime(obj.LastModified),
			})
		}

		if !aws.ToBool(output.IsTruncated) {
			break
		}
		continuationToken = output.NextContinuationToken
	}

	return items, nil
}
