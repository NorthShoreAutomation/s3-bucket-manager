package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/httpresolve"
	"github.com/dcorbell/s3m/internal/safetext"
)

var (
	httpCopyPartSize    string
	httpCopyConcurrency int
	httpCopyOverwrite   bool
	// httpCopyAllowPrivate permits loopback, private and link-local sources.
	httpCopyAllowPrivate bool
)

var httpCopyCmd = &cobra.Command{
	Use:   "http-copy <url> s3://<bucket>/<key-or-prefix>[/]",
	Short: "Stream a file from an HTTP URL directly into S3",
	Long: `Stream a remote file (or WeTransfer share link) directly into an S3 bucket
via multipart upload — no temporary local storage required.

The destination key argument accepts two forms:
  s3://bucket/path/to/file.zip   — verbatim key
  s3://bucket/path/to/prefix/   — trailing slash: derive filename from response

The --part-size flag accepts human-readable sizes such as 128MiB, 64MB, 1GiB,
or a plain integer (bytes). MB and MiB are treated as equivalent binary units
(1 MiB = 1 048 576 bytes) for simplicity, since S3 documentation conflates them.

An existing object is never replaced unless --overwrite is given.
--overwrite needs an explicit destination key (no trailing slash). With
--overwrite the object is replaced only if it has not changed since it was
checked; if the check itself is denied, it is replaced unconditionally.

Sources on loopback, private, link-local and other internal addresses
(including the cloud metadata service) are refused, also after a redirect.
Use --allow-private-network for a trusted internal source. With an HTTP
proxy, s3m checks the source's resolved address before the request; the
proxy resolves it again, so that check is best effort.`,
	Args: cobra.ExactArgs(2),
	RunE: runHTTPCopy,
}

// s3DestPattern matches s3://<bucket>/<key> where bucket is non-empty and a
// slash separator is required between bucket and key (key may be empty).
var s3DestPattern = regexp.MustCompile(`^s3://([^/]+)/(.*)$`)

// parseS3Dest splits an s3://bucket/key string into its components.
// Returns an error when the format is wrong or the bucket name is not valid.
func parseS3Dest(dest string) (bucket, key string, err error) {
	m := s3DestPattern.FindStringSubmatch(dest)
	if m == nil {
		return "", "", fmt.Errorf("destination must be in the form s3://<bucket>/<key>, got %q", dest)
	}
	// The destination bucket already exists, so only its shape is checked;
	// creation rules would reject older valid names.
	if err := awsClient.ValidateExistingBucketName(m[1]); err != nil {
		return "", "", fmt.Errorf("invalid bucket name %q: %w", m[1], err)
	}
	return m[1], m[2], nil
}

// parseByteSize parses a human-readable byte size string into an int64.
// Recognized suffixes (case-insensitive): B, KB, MB, GB, KiB, MiB, GiB.
// MB and MiB are treated as the same binary unit (1 048 576 bytes).
// A bare integer is returned as-is. An empty string returns 0.
func parseByteSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}

	// Find where the numeric prefix ends.
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("invalid byte size %q: must start with a number", s)
	}

	num, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte size %q: %w", s, err)
	}

	suffix := strings.ToLower(strings.TrimSpace(s[i:]))
	switch suffix {
	case "", "b":
		return num, nil
	case "kb", "kib":
		return num * 1024, nil
	case "mb", "mib":
		return num * 1024 * 1024, nil
	case "gb", "gib":
		return num * 1024 * 1024 * 1024, nil
	default:
		return 0, fmt.Errorf("invalid byte size %q: unrecognized suffix %q", s, suffix)
	}
}

// formatBytes renders a byte count as a compact human-readable string.
func formatBytes(b int64) string {
	const (
		gib = 1 << 30
		mib = 1 << 20
		kib = 1 << 10
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/gib)
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/mib)
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/kib)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// formatDuration renders a duration in h/m/s form, dropping leading zero components.
func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func runHTTPCopy(cmd *cobra.Command, args []string) error {
	rawURL := args[0]
	dest := args[1]

	bucket, key, err := parseS3Dest(dest)
	if err != nil {
		return err
	}

	// With a trailing slash the server's file name picks the key, so
	// --overwrite would let the server choose which object to replace.
	if httpCopyOverwrite && (key == "" || strings.HasSuffix(key, "/")) {
		return fmt.Errorf("--overwrite needs an explicit destination key, e.g. s3://%s/%sname.ext", bucket, key)
	}

	if httpCopyConcurrency < 0 {
		return fmt.Errorf("--concurrency must be 0 or greater, got %d", httpCopyConcurrency)
	}

	partSize, err := parseByteSize(httpCopyPartSize)
	if err != nil {
		return fmt.Errorf("--part-size: %w", err)
	}

	ctx := context.Background()
	client, err := connect(ctx)
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	bucketRegion := bucketRegionFor(ctx, client, bucket, stderr)

	// Throttled progress reporting: one line per second written to stderr.
	var (
		lastPrint   time.Time
		startTime   = time.Now()
		lastDone    int64
		lastPrinted int64
		midLine     bool // a progress line without a newline is on screen
	)

	progress := func(p httpcopy.Progress) {
		now := time.Now()

		if p.Phase == "done" {
			elapsed := now.Sub(startTime)
			fmt.Fprintf(stderr, "\r\033[K[done] %s  %s  elapsed %s\n",
				safetext.Clean(p.Filename),
				formatBytes(p.BytesDone),
				formatDuration(elapsed),
			)
			midLine = false
			return
		}

		if p.Phase == "resolving" {
			if p.ResolvedURL != "" {
				fmt.Fprintf(stderr, "\r\033[K[resolving] %s\n", httpresolve.RedactURL(p.ResolvedURL))
			}
			return
		}

		// Throttle to one update per second.
		if now.Sub(lastPrint) < time.Second {
			return
		}

		elapsed := now.Sub(startTime)
		interval := now.Sub(lastPrint)
		if lastPrint.IsZero() {
			interval = elapsed
		}

		// Compute throughput over the last interval.
		var speed int64
		if interval > 0 {
			speed = int64(float64(p.BytesDone-lastDone) / interval.Seconds())
		}

		lastDone = p.BytesDone
		lastPrint = now
		lastPrinted = p.BytesDone
		midLine = true

		filename := p.Filename
		if filename == "" {
			filename = key
		}
		filename = safetext.Clean(filename)

		if p.BytesTotal < 0 {
			// Content-Length unknown — no percent or ETA.
			fmt.Fprintf(stderr, "\r\033[K[uploading] %s  %s  %s/s",
				filename,
				formatBytes(p.BytesDone),
				formatBytes(speed),
			)
			return
		}

		var pct float64
		if p.BytesTotal > 0 {
			pct = float64(p.BytesDone) / float64(p.BytesTotal) * 100
		}

		var etaStr string
		if speed > 0 && p.BytesTotal > p.BytesDone {
			remaining := time.Duration(float64(p.BytesTotal-p.BytesDone)/float64(speed)) * time.Second
			etaStr = "  ETA " + formatDuration(remaining)
		}

		fmt.Fprintf(stderr, "\r\033[K[uploading] %s  %s / %s (%.1f%%)  %s/s%s",
			filename,
			formatBytes(p.BytesDone),
			formatBytes(p.BytesTotal),
			pct,
			formatBytes(speed),
			etaStr,
		)
	}

	_ = lastPrinted // used only for tracking; suppress unused warning

	opts := httpcopy.Options{
		URL:         rawURL,
		Bucket:      bucket,
		Key:         key,
		Region:      bucketRegion,
		PartSize:    partSize,
		Concurrency: httpCopyConcurrency,
		Progress:    progress,
		Conditional: true, // nil Condition: If-None-Match: *
		// Off by default: a URL from someone else must not reach internal
		// services or the instance metadata service.
		AllowPrivateNetwork: httpCopyAllowPrivate,
	}
	if httpCopyOverwrite {
		if err := prepareOverwrite(ctx, client, &opts, stderr); err != nil {
			return httpCopyError(bucket, opts.Key, err)
		}
	}

	finalKey, err := httpcopy.Run(ctx, client, opts)
	if err != nil {
		if midLine {
			fmt.Fprintln(stderr)
		}
		return httpCopyError(bucket, finalKey, err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Uploaded to %s\n", safetext.Clean("s3://"+bucket+"/"+finalKey))
	return nil
}

// prepareOverwrite makes the upload replace only the object it saw. When the
// destination cannot be read, the user asked to overwrite, so it warns and
// uploads unconditionally.
//
// opts.Key is always explicit here: runHTTPCopy refuses --overwrite with a
// trailing-slash destination.
func prepareOverwrite(ctx context.Context, client *awsClient.Client, opts *httpcopy.Options, warnings io.Writer) error {
	condition, err := client.ObjectWriteCondition(ctx, opts.Bucket, opts.Key, opts.Region)
	switch {
	case err == nil:
		opts.Condition = condition // nil when absent: If-None-Match: *
	case errors.Is(err, awsClient.ErrDestinationUnverifiable):
		fmt.Fprintf(warnings, "Warning: cannot read %s to check it; replacing it without a change check.\n", safetext.Clean("s3://"+opts.Bucket+"/"+opts.Key))
		opts.Conditional = false
	default:
		return err
	}
	return nil
}

// httpCopyError explains a refused conditional write or source address.
func httpCopyError(bucket, key string, err error) error {
	if errors.Is(err, httpcopy.ErrPrivateNetwork) {
		return &cliError{msg: err.Error(), hint: "Use --allow-private-network if this is a trusted internal source.", err: err}
	}
	if awsClient.Explain(err).Kind != awsClient.KindPrecondition {
		return err
	}
	dest := fmt.Sprintf("s3://%s/%s", bucket, key)
	if httpCopyOverwrite {
		return &cliError{msg: "Destination changed during the copy: " + dest + ". Nothing was overwritten. Run the command again to replace it.", err: err}
	}
	return &cliError{msg: "Destination exists: " + dest + ". Nothing was overwritten. Use --overwrite to replace it.", err: err}
}

func init() {
	httpCopyCmd.Flags().BoolVar(&httpCopyOverwrite, "overwrite", false,
		"Replace an existing object (only if it does not change during the copy)")
	httpCopyCmd.Flags().BoolVar(&httpCopyAllowPrivate, "allow-private-network", false,
		"Allow sources on loopback, private and link-local addresses (trusted internal sources only)")
	httpCopyCmd.Flags().StringVar(&httpCopyPartSize, "part-size", "0",
		`Multipart upload part size, e.g. 128MiB, 64MB, 1GiB, or bytes (0 = auto)`)
	httpCopyCmd.Flags().IntVar(&httpCopyConcurrency, "concurrency", 0,
		"Number of concurrent upload parts (0 = uploader default)")

	rootCmd.AddCommand(httpCopyCmd)
}
