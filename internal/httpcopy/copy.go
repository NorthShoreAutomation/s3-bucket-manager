// Package httpcopy orchestrates streaming a remote file (optionally behind a
// WeTransfer share URL) directly into an S3 bucket via multipart upload.
//
// The public surface is intentionally small: callers construct an Options,
// provide an Uploader (satisfied by *aws.Client), and call Run.  Progress
// events are delivered through a nil-safe callback. The caller is responsible
// for throttling its UI; httpcopy never spawns background goroutines or
// time-based timers.
package httpcopy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/dcorbell/s3m/internal/httpresolve"
	"github.com/dcorbell/s3m/internal/partsize"
	"github.com/dcorbell/s3m/internal/progress"
	"github.com/dcorbell/s3m/internal/safetext"
)

// Progress is a snapshot of the copy operation delivered to Options.Progress.
// BytesTotal is -1 when the server did not send a Content-Length.
type Progress struct {
	BytesDone   int64
	BytesTotal  int64  // -1 if unknown
	ResolvedURL string // set once after any URL resolution step
	Filename    string // final S3 key chosen
	Phase       string // "resolving" | "uploading" | "done"
	// PartSize is the multipart part size: the uploader reads a whole part
	// from the source before it sends it. 0 until uploading.
	PartSize int64
	// SourceDone is true once the source has sent all its data, so a pause
	// in BytesDone is the last parts being sent, not a stalled source.
	SourceDone bool
}

// Options configures a single Run invocation.
type Options struct {
	URL         string // WeTransfer share URL or direct HTTP URL
	Bucket      string
	Key         string // if empty OR ends with "/", derive filename from response
	Region      string
	PartSize    int64          // bytes; 0 => auto-computed from Content-Length
	Concurrency int            // 0 => uploader default
	Progress    func(Progress) // nil-safe; called on state changes and data reads
	HTTPClient  *http.Client   // nil => internal client that refuses private addresses
	// AllowPrivateNetwork lets the internal client connect to loopback,
	// private and link-local addresses, for trusted internal sources.
	AllowPrivateNetwork bool
	Conditional         bool    // require conditional destination protection
	Condition           *string // nil requires absence; otherwise reviewed ETag

	// idleTimeout is how long a read may wait for source data before the
	// copy is stopped; 0 means defaultIdleTimeout. Tests shorten it.
	idleTimeout time.Duration
}

// Uploader is the interface satisfied by *aws.Client.  Declaring it here keeps
// httpcopy free of AWS SDK types at the package boundary and lets tests inject
// a fake.
type Uploader interface {
	UploadStream(ctx context.Context, bucket, key, region string, body io.Reader, partSize int64, concurrency int) error
}

// ConditionalUploader protects the destination against concurrent replacement.
type ConditionalUploader interface {
	UploadStreamConditional(context.Context, string, string, string, io.Reader, int64, int, *string) error
}

// Resolved is safe to display before starting an upload.
type Resolved struct {
	URL        string
	Key        string
	BytesTotal int64
}

// Resolve obtains the source filename and size without writing to S3.
func Resolve(ctx context.Context, opt Options) (Resolved, error) {
	resp, directURL, key, err := prepare(ctx, opt)
	if err != nil {
		return Resolved{}, err
	}
	defer resp.Body.Close() //nolint:errcheck
	return Resolved{URL: directURL, Key: key, BytesTotal: resp.ContentLength}, nil
}

// defaultClient returns the client for opt's source: see guardedClient.
func defaultClient(opt Options) *http.Client {
	return guardedClient(netPolicy{allowPrivate: opt.AllowPrivateNetwork})
}

// Run resolves opt.URL, streams the response body to S3 via up, and returns
// the final S3 key.
//
// WeTransfer detection: if the URL host has suffix "wetransfer.com" the share
// link is resolved to a direct download URL via httpresolve.ResolveDirectLink.
// Otherwise the URL is used as-is.
//
// Key derivation (in precedence order when opt.Key is empty or ends with "/"):
//  1. Content-Disposition filename parameter from the direct HTTP response.
//  2. Fallback filename returned by the WeTransfer resolver (<transfer_id>.zip).
//  3. Last path segment of the direct URL, unless its path may be a secret:
//     a WeTransfer link (we.tl or an unresolved wetransfer.com URL) or a
//     non-ASCII host (httpresolve.PathIsSecret).
//
// The resolved key is always sanitized by stripping any leading "/".
// If the upload itself fails, the resolved key is returned with the error.
func Run(ctx context.Context, up Uploader, opt Options) (key string, err error) {
	emit := func(p Progress) {
		if opt.Progress != nil {
			opt.Progress(p)
		}
	}
	// The source request has its own context so a stalled read can be
	// cancelled without cancelling the S3 upload's cleanup.
	srcCtx, cancelSource := context.WithCancel(ctx)
	defer cancelSource()
	resp, _, key, err := prepare(srcCtx, opt)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	idle := opt.idleTimeout
	if idle <= 0 {
		idle = defaultIdleTimeout
	}
	body := &idleReader{r: resp.Body, idle: idle, abort: cancelSource}

	// Compute part size.
	partSize := opt.PartSize
	if partSize <= 0 {
		partSize = partsize.Auto(resp.ContentLength)
	}

	// Determine BytesTotal for progress; -1 when unknown.
	bytesTotal := resp.ContentLength
	if bytesTotal == 0 {
		bytesTotal = -1
	}

	// Wrap response body with a counting reader for progress callbacks.
	// BytesDone counts bytes read from the source, not bytes sent to S3.
	var onRead func(int64)
	if opt.Progress != nil {
		onRead = func(done int64) {
			emit(Progress{
				Phase:      "uploading",
				BytesDone:  done,
				BytesTotal: bytesTotal,
				Filename:   key,
				PartSize:   partSize,
			})
		}
	}
	counted := progress.NewReader(body, onRead)
	var cr io.Reader = counted
	if opt.Progress != nil {
		cr = &endReader{r: counted, onEnd: func() {
			emit(Progress{
				Phase:      "uploading",
				BytesDone:  counted.Done(),
				BytesTotal: bytesTotal,
				Filename:   key,
				PartSize:   partSize,
				SourceDone: true,
			})
		}}
	}

	var uploadErr error
	if opt.Conditional {
		safe, ok := up.(ConditionalUploader)
		if !ok {
			return "", fmt.Errorf("uploader cannot protect the reviewed destination")
		}
		uploadErr = safe.UploadStreamConditional(ctx, opt.Bucket, key, opt.Region, cr, partSize, opt.Concurrency, opt.Condition)
	} else {
		uploadErr = up.UploadStream(ctx, opt.Bucket, key, opt.Region, cr, partSize, opt.Concurrency)
	}
	if uploadErr != nil {
		return key, fmt.Errorf("could not upload to s3://%s/%s: %w", opt.Bucket, key, uploadErr)
	}

	finalDone := counted.Done()
	emit(Progress{
		Phase:      "done",
		BytesDone:  finalDone,
		BytesTotal: finalDone,
		Filename:   key,
	})

	return key, nil
}

// withRedirectCheck is a shallow copy of client whose transport refuses a
// redirect with a Location that does not parse. net/http's own error for
// that quotes the raw Location, which can hold a signed token; this one
// gives only the status.
func withRedirectCheck(client *http.Client) *http.Client {
	c := *client
	c.Transport = redirectCheck{base: client.Transport}
	return &c
}

type redirectCheck struct{ base http.RoundTripper }

func (t redirectCheck) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if loc := resp.Header.Get("Location"); loc != "" {
			if _, err := req.URL.Parse(loc); err != nil {
				resp.Body.Close()
				return nil, fmt.Errorf("source returned HTTP %d with an invalid redirect location", resp.StatusCode)
			}
		}
	}
	return resp, nil
}

// prepare opens the source only long enough to obtain its authoritative name.
func prepare(ctx context.Context, opt Options) (*http.Response, string, string, error) {
	client := opt.HTTPClient
	if client == nil {
		client = defaultClient(opt)
	}
	client = withRedirectCheck(client)
	directURL := opt.URL
	fallback := ""
	parsed, err := url.Parse(opt.URL)
	if err != nil {
		// url.Parse quotes the whole URL in its error; keep only the cause.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, "", "", fmt.Errorf("could not parse source URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, "", "", fmt.Errorf("source URL must use HTTP or HTTPS")
	}
	if parsed.Host == "" {
		return nil, "", "", fmt.Errorf("source URL requires a host")
	}
	if httpresolve.IsWeTransferHost(parsed.Host) {
		if opt.Progress != nil {
			opt.Progress(Progress{Phase: "resolving", BytesTotal: -1})
		}
		directURL, fallback, err = httpresolve.ResolveDirectLink(ctx, client, opt.URL)
		if err != nil {
			return nil, "", "", fmt.Errorf("could not resolve WeTransfer URL: %w", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, directURL, nil)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, "", "", fmt.Errorf("could not build source request for %s: %w", httpresolve.RedactURL(directURL), err)
	}
	resp, err := client.Do(req)
	if err != nil {
		// A refused address is reported on its own, without the dial noise.
		var private *privateAddrError
		if errors.As(err, &private) {
			return nil, "", "", private
		}
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, "", "", fmt.Errorf("could not fetch source: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The body is the server's text: it is not shown, because it can
		// be large and can carry terminal escape sequences.
		resp.Body.Close()
		return nil, "", "", statusError(resp)
	}
	key, err := deriveKey(opt.Key, resp.Header.Get("Content-Disposition"), fallback, directURL)
	if err != nil {
		resp.Body.Close()
		return nil, "", "", err
	}
	if key == "" || strings.HasSuffix(key, "/") {
		resp.Body.Close()
		return nil, "", "", fmt.Errorf("source has no filename; enter a destination filename")
	}
	if opt.Progress != nil {
		opt.Progress(Progress{Phase: "resolving", ResolvedURL: directURL, Filename: key, BytesTotal: resp.ContentLength})
	}
	return resp, directURL, key, nil
}

// statusError describes a non-2xx source response by its status code and
// content type only.
func statusError(resp *http.Response) error {
	msg := fmt.Sprintf("source returned HTTP %d", resp.StatusCode)
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if mediaType, _, err := mime.ParseMediaType(ct); err == nil {
			msg += " (" + safetext.Clean(mediaType) + ")"
		}
	}
	return errors.New(msg)
}

// ErrUnsafeSourceName is returned when the file name the source supplies
// holds anything safetext.Clean would escape: control, invisible or
// text-direction characters, a backslash, or invalid UTF-8. Such a name
// would become the object key and could not be shown as it is, so it is
// refused rather than altered.
var ErrUnsafeSourceName = errors.New("the source's file name contains control, invisible, text-direction or backslash characters, or invalid UTF-8; give an explicit destination key")

// unsafeName reports whether name holds a rune that could drive a
// terminal or disguise the name, or invalid UTF-8.
func unsafeName(name string) bool {
	return safetext.Clean(name) != name
}

// deriveKey computes the final S3 key from the caller's opt.Key, the
// Content-Disposition header, the WeTransfer resolver fallback filename, and
// the direct URL's last path segment.
//
// Precedence when opt.Key is empty or ends with "/":
//  1. Content-Disposition filename (authoritative source on the actual file).
//  2. WeTransfer resolver fallback (<transfer_id>.zip).
//  3. Last path segment of the direct URL, unless its path may be a secret:
//     a WeTransfer link (we.tl or an unresolved wetransfer.com URL) or a
//     non-ASCII host (httpresolve.PathIsSecret).
//
// The base is then appended to the opt.Key prefix and the result is sanitized
// by stripping any leading "/". A derived name that safetext.Clean would
// change is refused with ErrUnsafeSourceName.
func deriveKey(optKey, contentDisposition, resolverFilename, directURL string) (string, error) {
	// Verbatim key: non-empty and does not end with "/".
	if optKey != "" && !strings.HasSuffix(optKey, "/") {
		return optKey, nil
	}

	base := filenameFromContentDisposition(contentDisposition)
	if base == "" {
		base = resolverFilename
	}
	if base == "" && !secretPath(directURL) {
		base = lastPathSegment(directURL)
	}

	if unsafeName(base) {
		return "", ErrUnsafeSourceName
	}
	result := optKey + base
	return strings.TrimPrefix(result, "/"), nil
}

// filenameFromContentDisposition parses a Content-Disposition header value and
// returns the filename parameter, sanitized to just the basename - any
// directory components are stripped to prevent a hostile server from steering
// the S3 key outside the caller's intended prefix (e.g., filename="../../foo").
// Returns an empty string when absent, malformed, or when the sanitized result
// is empty or "." / "..".
func filenameFromContentDisposition(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	raw := params["filename"]
	if raw == "" {
		return ""
	}
	base := path.Base(raw)
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	return base
}

// secretPath reports whether rawURL's path may be a secret
// (httpresolve.PathIsSecret): a WeTransfer link or a non-ASCII host.
func secretPath(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err != nil || httpresolve.PathIsSecret(u.Host)
}

// lastPathSegment returns the final non-empty path segment of rawURL, or
// "" when there is none or it is "." or "..". It never falls back to the
// URL itself: its query can hold a signature, and the result becomes the
// object key, which is stored and printed.
func lastPathSegment(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	segments := strings.Split(parsed.Path, "/")
	for i := len(segments) - 1; i >= 0; i-- {
		switch segments[i] {
		case "":
			continue
		case ".", "..":
			return ""
		default:
			return segments[i]
		}
	}
	return ""
}
