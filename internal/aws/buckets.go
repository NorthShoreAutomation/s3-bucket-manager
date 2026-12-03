package aws

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/dcorbell/s3m/internal/model"
)

// ListBuckets returns every page and keeps unreadable public settings unknown.
// Region comes from the listing, with a lookup for older bucket responses.
func (c *Client) ListBuckets(ctx context.Context) ([]model.Bucket, error) {
	paginator := s3.NewListBucketsPaginator(c.S3, &s3.ListBucketsInput{})
	var source []s3types.Bucket
	tokens := make(map[string]bool)
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("could not list buckets: %w", err)
		}
		source = append(source, page.Buckets...)
		token := aws.ToString(page.ContinuationToken)
		if token != "" {
			if tokens[token] {
				return nil, errors.New("bucket list pagination did not advance")
			}
			tokens[token] = true
		}
	}
	buckets := make([]model.Bucket, len(source))
	for i, b := range source {
		buckets[i] = model.Bucket{Name: aws.ToString(b.Name), CreationDate: aws.ToTime(b.CreationDate), Region: aws.ToString(b.BucketRegion)}
	}
	forEachBounded(len(buckets), func(idx int) {
		b := &buckets[idx]
		if b.Region == "" {
			if resolved, err := c.GetBucketRegion(ctx, b.Name); err == nil {
				b.Region = resolved
			}
		}
		b.IsPublic, b.AccessKnown, _ = c.PublicAccessStatus(ctx, b.Name, b.Region)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return buckets, nil
}

// withBucketRegion returns an s3 option that pins the request to the bucket's
// region, avoiding 301 PermanentRedirect when the client default region differs.
func withBucketRegion(region string) func(*s3.Options) {
	return func(o *s3.Options) {
		if region != "" {
			o.Region = region
		}
	}
}

// CreateBucket creates an S3 bucket with public access blocked by default.
func (c *Client) CreateBucket(ctx context.Context, name, region string) error {
	input := &s3.CreateBucketInput{
		Bucket: aws.String(name),
	}

	// us-east-1 must NOT have a LocationConstraint
	if region != "" && region != "us-east-1" {
		input.CreateBucketConfiguration = &s3types.CreateBucketConfiguration{
			LocationConstraint: s3types.BucketLocationConstraint(region),
		}
	}

	_, err := c.S3.CreateBucket(ctx, input)
	if err != nil {
		return fmt.Errorf("could not create bucket %q: %w", name, err)
	}

	// Block all public access by default
	_, err = c.S3.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{
		Bucket: aws.String(name),
		PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{
			BlockPublicAcls:       aws.Bool(true),
			BlockPublicPolicy:     aws.Bool(true),
			IgnorePublicAcls:      aws.Bool(true),
			RestrictPublicBuckets: aws.Bool(true),
		},
	})
	if err != nil {
		return &PartialBucketCreationError{Bucket: name, Err: err}
	}

	return nil
}

// PartialBucketCreationError identifies a created bucket whose setup failed.
type PartialBucketCreationError struct {
	Bucket string
	Err    error
}

func (e *PartialBucketCreationError) Error() string {
	return fmt.Sprintf("bucket %q was created but public access setup failed: %v. Inspect this bucket before retrying", e.Bucket, e.Err)
}
func (e *PartialBucketCreationError) Unwrap() error { return e.Err }

// DeleteBucket deletes an S3 bucket. Retries on 409 (BucketNotEmpty) since S3
// is eventually consistent after emptying - objects may still appear briefly.
func (c *Client) DeleteBucket(ctx context.Context, name, region string) error {
	opts := withBucketRegion(region)
	for attempt := range 5 {
		_, err := c.S3.DeleteBucket(ctx, &s3.DeleteBucketInput{
			Bucket: aws.String(name),
		}, opts)
		if err == nil {
			return nil
		}
		// Check if it's a 409 BucketNotEmpty - retry after a delay
		if Explain(err).Code == "BucketNotEmpty" && attempt < 4 {
			timer := time.NewTimer(time.Duration(attempt+1) * 2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		return fmt.Errorf("could not delete bucket %q: %w", name, err)
	}
	return nil
}

// EmptyBucket deletes all objects (including versions) from a bucket.
// onProgress is called after each batch with the total number of objects deleted so far.
// Pass nil to skip progress reporting.
func (c *Client) EmptyBucket(ctx context.Context, name, region string, onProgress func(deleted int64)) error {
	opts := withBucketRegion(region)

	var totalDeleted int64
	var keyMarker, versionMarker *string
	for {
		versions, err := c.listObjectVersions(ctx, &s3.ListObjectVersionsInput{
			Bucket:          aws.String(name),
			KeyMarker:       keyMarker,
			VersionIdMarker: versionMarker,
		}, opts)
		if err != nil {
			return fmt.Errorf("could not list objects in %q: %w", name, err)
		}

		var objects []s3types.ObjectIdentifier
		for _, v := range versions.Versions {
			objects = append(objects, s3types.ObjectIdentifier{
				Key:       v.Key,
				VersionId: v.VersionId,
			})
		}
		for _, dm := range versions.DeleteMarkers {
			objects = append(objects, s3types.ObjectIdentifier{
				Key:       dm.Key,
				VersionId: dm.VersionId,
			})
		}

		if len(objects) > 0 {
			output, err := c.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(name),
				Delete: &s3types.Delete{
					Objects: objects,
					Quiet:   aws.Bool(true),
				},
			}, opts)
			if err != nil {
				return fmt.Errorf("could not delete objects in %q: %w", name, err)
			}
			// Quiet mode reports only failures, so everything not listed in
			// Errors was deleted.
			totalDeleted += int64(len(objects) - len(output.Errors))
			if onProgress != nil {
				onProgress(totalDeleted)
			}
			if len(output.Errors) > 0 {
				return emptyBucketDeleteError(name, output.Errors)
			}
		}

		if !aws.ToBool(versions.IsTruncated) {
			break
		}
		keyMarker = versions.NextKeyMarker
		versionMarker = versions.NextVersionIdMarker
	}
	return nil
}

// IsBucketEmpty does a real-time check (not CloudWatch) for objects in a bucket.
func (c *Client) IsBucketEmpty(ctx context.Context, name, region string) (bool, error) {
	opts := withBucketRegion(region)
	output, err := c.listObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(name),
		MaxKeys: aws.Int32(1),
	}, opts)
	if err != nil {
		return false, fmt.Errorf("could not check bucket contents: %w", err)
	}
	return aws.ToInt32(output.KeyCount) == 0, nil
}

// BucketStats holds pre-computed stats from CloudWatch.
type BucketStats struct {
	ObjectCount int64
	SizeBytes   int64
	Known       bool
	UpdatedAt   time.Time
}

// GetBucketStats fetches object count and size from CloudWatch daily metrics.
// Queries CloudWatch in the bucket's region since S3 metrics are published there.
func (c *Client) GetBucketStats(ctx context.Context, bucket, region string) (BucketStats, error) {
	now := time.Now()
	start := now.Add(-48 * time.Hour) // look back 2 days to ensure we get a data point

	objectCount, countErr := c.getCloudWatchMetric(ctx, bucket, "NumberOfObjects", "AllStorageTypes", region, start, now)
	sizeBytes, sizeErr := c.getCloudWatchMetric(ctx, bucket, "BucketSizeBytes", "StandardStorage", region, start, now)
	stats := BucketStats{ObjectCount: int64(objectCount.value), SizeBytes: int64(sizeBytes.value), Known: objectCount.known && sizeBytes.known}
	if stats.Known {
		stats.UpdatedAt = objectCount.at
		if sizeBytes.at.Before(stats.UpdatedAt) {
			stats.UpdatedAt = sizeBytes.at
		}
	}
	return stats, errors.Join(countErr, sizeErr)
}

type cloudWatchSample struct {
	value float64
	at    time.Time
	known bool
}

func (c *Client) getCloudWatchMetric(ctx context.Context, bucket, metricName, storageType, region string, start, end time.Time) (cloudWatchSample, error) {
	if c.CloudWatch == nil {
		return cloudWatchSample{}, errors.New("daily metrics are unavailable")
	}
	output, err := c.CloudWatch.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/S3"), MetricName: aws.String(metricName), Dimensions: []cwtypes.Dimension{{Name: aws.String("BucketName"), Value: aws.String(bucket)}, {Name: aws.String("StorageType"), Value: aws.String(storageType)}}, StartTime: &start, EndTime: &end, Period: aws.Int32(86400), Statistics: []cwtypes.Statistic{cwtypes.StatisticAverage},
	}, func(o *cloudwatch.Options) {
		if region != "" {
			o.Region = region
		}
	})
	if err != nil {
		return cloudWatchSample{}, fmt.Errorf("could not read %s daily metric: %w", metricName, err)
	}
	var latest cloudWatchSample
	if output == nil {
		return latest, nil
	}
	for _, dp := range output.Datapoints {
		if dp.Timestamp == nil || dp.Timestamp.IsZero() || dp.Average == nil || math.IsNaN(*dp.Average) || math.IsInf(*dp.Average, 0) || *dp.Average < 0 {
			continue
		}
		if !latest.known || dp.Timestamp.After(latest.at) {
			latest = cloudWatchSample{value: *dp.Average, at: *dp.Timestamp, known: true}
		}
	}
	return latest, nil
}

// GetBucketObjectCount returns the object count from CloudWatch (convenience wrapper).
func (c *Client) GetBucketObjectCount(ctx context.Context, bucket, region string) (int64, error) {
	stats, err := c.GetBucketStats(ctx, bucket, region)
	if err == nil && !stats.Known {
		err = errors.New("daily bucket metrics have no usable samples")
	}
	return stats.ObjectCount, err
}

// GetBucketRegion returns the bucket's actual region using a HeadBucket-based
// lookup that works cross-region and with credentials that lack
// s3:GetBucketLocation (e.g. bucket-scoped access keys). Falls back to
// GetBucketLocation only if HeadBucket yields no region header.
func (c *Client) GetBucketRegion(ctx context.Context, bucket string) (string, error) {
	region, err := manager.GetBucketRegion(ctx, c.S3, bucket)
	if err == nil && region != "" {
		return region, nil
	}

	// Fallback: some edge cases (anonymous-blocked buckets, proxies) hide the
	// x-amz-bucket-region header. Try GetBucketLocation as a best-effort.
	if locOutput, locErr := c.S3.GetBucketLocation(ctx, &s3.GetBucketLocationInput{
		Bucket: aws.String(bucket),
	}); locErr == nil {
		r := string(locOutput.LocationConstraint)
		if r == "" {
			r = "us-east-1"
		}
		return r, nil
	}

	if err != nil {
		return "", fmt.Errorf("could not get region for %q: %w", bucket, err)
	}
	return "", fmt.Errorf("could not get region for %q", bucket)
}

// emptyBucketDeleteError describes the per-key failures from one
// DeleteObjects batch, naming the first failing key and keeping its error code.
func emptyBucketDeleteError(bucket string, failures []s3types.Error) error {
	noun := "object versions"
	if len(failures) == 1 {
		noun = "object version"
	}
	first := failures[0]
	key := fmt.Sprintf("%q", aws.ToString(first.Key))
	if v := aws.ToString(first.VersionId); v != "" {
		key += " (" + v + ")"
	}
	return fmt.Errorf("could not delete %d %s in %q; first: %s: %s: %s",
		len(failures), noun, bucket, key, aws.ToString(first.Code), aws.ToString(first.Message))
}
