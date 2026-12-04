package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ErrDestinationUnverifiable means the credentials may not read the upload
// destination, so whether an object already exists there is unknown. This is
// common for write-only keys: without s3:GetObject the HeadObject is denied, and
// without s3:ListBucket a missing object also reads as 403 rather than 404.
//
// Callers may still upload by passing a nil condition to UploadStreamConditional.
// That sends If-None-Match: *, so S3 itself refuses (412 PreconditionFailed)
// to replace an existing object; the upload fails rather than overwrites.
var ErrDestinationUnverifiable = errors.New("destination cannot be verified")

// ObjectWriteCondition distinguishes a missing destination from an unreadable one.
// A nil condition with a nil error means absent; a non-nil condition identifies
// the current object. A denied check returns a nil condition and an error that
// wraps both ErrDestinationUnverifiable and the original error. Any other
// failure is fatal.
func (c *Client) ObjectWriteCondition(ctx context.Context, bucket, key, region string) (*string, error) {
	out, err := c.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: sdkaws.String(bucket), Key: sdkaws.String(key)}, withBucketRegion(region))
	if err != nil {
		switch Explain(err).Kind {
		case KindNotFound:
			return nil, nil
		case KindDenied:
			return nil, fmt.Errorf("cannot check destination %q: %w: %w", key, ErrDestinationUnverifiable, err)
		}
		return nil, fmt.Errorf("cannot check destination %q: %w", key, err)
	}
	if out == nil || sdkaws.ToString(out.ETag) == "" {
		return nil, fmt.Errorf("cannot verify destination %q: missing object identifier", key)
	}
	return out.ETag, nil
}

// WriteDownloadSafely publishes only completed output. The callback writes into
// a private temporary file. New files use exclusive publication: a hard link,
// or an exclusive create and copy where hard links are unsupported (not atomic;
// see publishNew).
func WriteDownloadSafely(ctx context.Context, destination string, overwrite bool, download func(io.WriterAt) (int64, error)) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	before, err := os.Lstat(destination)
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	if err == nil {
		if !overwrite {
			return 0, fmt.Errorf("%w: destination exists: %s", os.ErrExist, destination)
		}
		if !before.Mode().IsRegular() {
			return 0, fmt.Errorf("destination is not a regular file: %s", destination)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".s3m-download-*")
	if err != nil {
		return 0, err
	}
	tempName := tmp.Name()
	defer os.Remove(tempName) //nolint:errcheck
	defer tmp.Close()         //nolint:errcheck
	n, err := download(tmp)
	if err != nil {
		return n, err
	}
	if err = ctx.Err(); err != nil {
		return n, err
	}
	if err = tmp.Sync(); err != nil {
		return n, err
	}
	if err = tmp.Close(); err != nil {
		return n, err
	}
	if err = ctx.Err(); err != nil {
		return n, err
	}
	if before != nil {
		current, statErr := os.Lstat(destination)
		if statErr != nil || !os.SameFile(before, current) || before.Size() != current.Size() || !before.ModTime().Equal(current.ModTime()) {
			return n, fmt.Errorf("destination changed during download: %s", destination)
		}
		if err = os.Rename(tempName, destination); err != nil {
			return n, fmt.Errorf("cannot publish download: %w", err)
		}
	} else if err = publishNew(tempName, destination); err != nil {
		return n, fmt.Errorf("cannot publish download without replacing another file: %w", err)
	}
	return n, nil
}

// Seams for tests: file systems without hard links can't be made on demand.
var (
	linkFile = os.Link
	copyFile = io.Copy
)

// publishNew moves a completed temporary file to a destination that must not
// exist. A hard link is atomic and fails if the destination appeared. File
// systems without hard links (FAT32, exFAT, some SMB/NFS/FUSE mounts) fall back
// to an exclusive create and copy, which also refuses an existing destination.
//
// The fallback is not atomic: the destination appears as soon as it is
// created and grows while the copy runs, so another program can see a partly
// written file. A failed copy removes it. The no-replace guarantee still holds.
func publishNew(tempName, destination string) error {
	err := linkFile(tempName, destination)
	if err == nil || !linkUnsupported(err) {
		return err
	}
	src, err := os.Open(tempName)
	if err != nil {
		return err
	}
	defer src.Close() //nolint:errcheck
	dst, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = copyFile(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		// The exclusive create made this file, so removing it replaces nothing.
		_ = os.Remove(destination)
		return err
	}
	return nil
}

// linkUnsupported reports a link failure that means "this file system or mount
// can't hard-link here", as opposed to a conflict or an I/O error.
func linkUnsupported(err error) bool {
	if errors.Is(err, os.ErrExist) {
		return false
	}
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, os.ErrPermission) {
		return true
	}
	for _, e := range linkUnsupportedErrnos {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
