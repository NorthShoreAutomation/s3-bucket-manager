package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// AutoPartSize returns an appropriate S3 multipart part size for the given
// content length, keeping the part count comfortably under the 10,000-part
// S3 cap. Disk uploads and URL copies (httpcopy) both use it. Pass 0 or
// negative for unknown size.
func AutoPartSize(contentLength int64) int64 {
	const (
		minPart      = 64 << 20  // 64 MiB, S3 minimum for non-final parts
		fallbackPart = 256 << 20 // 256 MiB when size is unknown
		safetyDiv    = 9500      // stay well under the 10,000-part S3 cap
	)
	if contentLength <= 0 {
		return fallbackPart
	}
	computed := (contentLength + safetyDiv - 1) / safetyDiv
	if computed < minPart {
		return minPart
	}
	return computed
}

// DownloadFile downloads an S3 object to dest using concurrent ranged GETs
// via manager.Downloader. partSize and concurrency are optional; pass 0 to
// use manager defaults. Returns bytes written. It parallelizes large
// downloads and has no 5 GiB ceiling.
//
//nolint:staticcheck // Retain the installed multipart manager for this phase.
func (c *Client) DownloadFile(ctx context.Context, bucket, key, region string, dest io.WriterAt, partSize int64, concurrency int) (int64, error) {
	downloader := manager.NewDownloader(c.S3, func(d *manager.Downloader) {
		if partSize > 0 {
			d.PartSize = partSize
		}
		if concurrency > 0 {
			d.Concurrency = concurrency
		}
	})
	var downloadOpts []func(*manager.Downloader)
	if region != "" {
		downloadOpts = append(downloadOpts, manager.WithDownloaderClientOptions(withBucketRegion(region)))
	}
	n, err := downloader.Download(ctx, dest, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}, downloadOpts...)
	if err != nil {
		return 0, fmt.Errorf("could not download %q: %w", key, err)
	}
	return n, nil
}

// GetObjectSize returns the size of an S3 object in bytes via HeadObject.
// Callers use it to seed progress-bar totals before a DownloadFile.
func (c *Client) GetObjectSize(ctx context.Context, bucket, key, region string) (int64, error) {
	opts := withBucketRegion(region)
	output, err := c.S3.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}, opts)
	if err != nil {
		return 0, fmt.Errorf("could not head %q: %w", key, err)
	}
	return aws.ToInt64(output.ContentLength), nil
}

// UploadStream uploads an io.Reader to S3 using multipart upload via manager.Uploader.
// partSize and concurrency are optional; pass 0 to use manager defaults.
//
// The feature/s3/manager package is marked deprecated in favor of
// feature/s3/transfermanager (discussion aws-sdk-go-v2#3306), but transfermanager
// is still in preview as of aws-sdk-go-v2 v1.41.x. Revisit once it reaches GA.
//
// Failed multipart transfers retry cleanup using a bounded context independent
// of cancellation. A bucket lifecycle rule remains useful if cleanup is denied.
//
//nolint:staticcheck // manager.Uploader is the current stable multipart API
func (c *Client) UploadStream(ctx context.Context, bucket, key, region string, body io.Reader, partSize int64, concurrency int) error {
	return c.uploadStream(ctx, bucket, key, region, body, partSize, concurrency, nil, false)
}

// UploadStreamConditional rejects newly created or changed destinations.
// A nil condition requires absence; otherwise it must match the reviewed ETag.
func (c *Client) UploadStreamConditional(ctx context.Context, bucket, key, region string, body io.Reader, partSize int64, concurrency int, condition *string) error {
	return c.uploadStream(ctx, bucket, key, region, body, partSize, concurrency, condition, true)
}

//nolint:staticcheck // manager remains the installed stable multipart API
func (c *Client) uploadStream(ctx context.Context, bucket, key, region string, body io.Reader, partSize int64, concurrency int, condition *string, conditional bool) error {
	uploader := manager.NewUploader(c.S3, func(u *manager.Uploader) {
		if partSize > 0 {
			u.PartSize = partSize
		}
		if concurrency > 0 {
			u.Concurrency = concurrency
		}
	})
	input := &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: body}
	if conditional {
		if condition == nil {
			input.IfNoneMatch = aws.String("*")
		} else {
			input.IfMatch = condition
		}
	}
	opts := manager.WithUploaderRequestOptions(withBucketRegion(region))
	_, err := uploader.Upload(ctx, input, opts)
	if err != nil {
		var failed manager.MultiUploadFailure
		if errors.As(err, &failed) && failed.UploadID() != "" {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			_, cleanupErr := c.S3.AbortMultipartUpload(cleanupCtx, &s3.AbortMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String(key), UploadId: aws.String(failed.UploadID())}, withBucketRegion(region))
			cancel()
			if cleanupErr != nil {
				return fmt.Errorf("could not upload %q: %w; multipart cleanup failed: %v", key, err, cleanupErr)
			}
		}
		return fmt.Errorf("could not upload %q: %w", key, err)
	}
	return nil
}
