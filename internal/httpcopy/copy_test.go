package httpcopy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// roundTripFunc allows constructing an http.RoundTripper from a plain function,
// matching the pattern used in internal/httpresolve/wetransfer_test.go.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// makeResponse is a convenience helper that builds an *http.Response.
func makeResponse(status int, body string, headers http.Header) *http.Response {
	h := headers
	if h == nil {
		h = make(http.Header)
	}
	return &http.Response{
		StatusCode:    status,
		Body:          io.NopCloser(strings.NewReader(body)),
		Header:        h,
		ContentLength: int64(len(body)),
	}
}

// fakeUploader captures the arguments passed to UploadStream for later inspection.
type fakeUploader struct {
	called      bool
	bucket      string
	key         string
	region      string
	body        []byte
	partSize    int64
	concurrency int
}

func (f *fakeUploader) UploadStream(_ context.Context, bucket, key, region string, body io.Reader, partSize int64, concurrency int) error {
	f.called = true
	f.bucket = bucket
	f.key = key
	f.region = region
	f.partSize = partSize
	f.concurrency = concurrency

	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.body = b
	return nil
}

// --------------------------------------------------------------------------
// TestRun_directURL
// --------------------------------------------------------------------------

func TestRun_directURL(t *testing.T) {
	const payloadSize = 10 * 1024 // 10 KiB
	payload := bytes.Repeat([]byte("x"), payloadSize)

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Body:          io.NopCloser(bytes.NewReader(payload)),
			Header:        make(http.Header),
			ContentLength: int64(payloadSize),
		}, nil
	})

	up := &fakeUploader{}
	opt := Options{
		URL:        "https://cdn.example.com/file.bin",
		Bucket:     "b",
		Key:        "prefix/",
		Region:     "us-east-1",
		HTTPClient: &http.Client{Transport: rt},
	}

	gotKey, err := Run(context.Background(), up, opt)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	if gotKey != "prefix/file.bin" {
		t.Errorf("returned key = %q; want %q", gotKey, "prefix/file.bin")
	}
	if up.key != "prefix/file.bin" {
		t.Errorf("uploader key = %q; want %q", up.key, "prefix/file.bin")
	}
	if up.bucket != "b" {
		t.Errorf("uploader bucket = %q; want %q", up.bucket, "b")
	}
	if up.region != "us-east-1" {
		t.Errorf("uploader region = %q; want %q", up.region, "us-east-1")
	}
	if !bytes.Equal(up.body, payload) {
		t.Errorf("uploader received %d bytes; want %d", len(up.body), len(payload))
	}
}

// --------------------------------------------------------------------------
// TestRun_wetransferDelegatesToResolver
//
// Content-Disposition wins over the WeTransfer resolver fallback filename when
// both are present. This is documented here and in deriveKey.
// --------------------------------------------------------------------------

func TestRun_wetransferContentDispositionWinsOverResolverFallback(t *testing.T) {
	const (
		csrfHTML    = `<html><head><meta name="csrf-token" content="T"></head></html>`
		downloadURL = "https://download.example/dl"
		dlPayload   = "a hundred bytes of content padding here to make up roughly that count"
	)

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		// WeTransfer CSRF handshake
		case r.Method == http.MethodGet && r.URL.String() == "https://wetransfer.com/":
			return makeResponse(http.StatusOK, csrfHTML, nil), nil

		// WeTransfer download API — returns a direct_link
		case r.Method == http.MethodPost &&
			strings.HasSuffix(r.URL.String(), "/download"):
			return makeResponse(http.StatusOK, `{"direct_link":"`+downloadURL+`"}`, nil), nil

		// Actual file download — responds with Content-Disposition
		case r.Method == http.MethodGet && r.URL.String() == downloadURL:
			h := http.Header{}
			h.Set("Content-Disposition", `attachment; filename="real.zip"`)
			return &http.Response{
				StatusCode:    http.StatusOK,
				Body:          io.NopCloser(strings.NewReader(dlPayload)),
				Header:        h,
				ContentLength: int64(len(dlPayload)),
			}, nil

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
			return nil, nil
		}
	})

	up := &fakeUploader{}
	opt := Options{
		URL:        "https://foo.wetransfer.com/downloads/TID/HASH",
		Bucket:     "b",
		Key:        "",
		HTTPClient: &http.Client{Transport: rt},
	}

	gotKey, err := Run(context.Background(), up, opt)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	// Content-Disposition "real.zip" wins over resolver fallback "TID.zip".
	if gotKey != "real.zip" {
		t.Errorf("returned key = %q; want %q (Content-Disposition wins over resolver fallback)", gotKey, "real.zip")
	}
	if up.key != "real.zip" {
		t.Errorf("uploader key = %q; want %q", up.key, "real.zip")
	}
}

// --------------------------------------------------------------------------
// TestRun_non2xxFromDirect
// --------------------------------------------------------------------------

func TestRun_non2xxFromDirect(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return makeResponse(http.StatusNotFound, "nope", nil), nil
	})

	up := &fakeUploader{}
	_, err := Run(context.Background(), up, Options{
		URL:        "https://cdn.example.com/missing.bin",
		Bucket:     "b",
		Key:        "k",
		HTTPClient: &http.Client{Transport: rt},
	})

	if err == nil {
		t.Fatal("expected error for 404 response, got nil")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("error %q does not mention 404", err.Error())
	}
	// The server's body is never shown: it can carry terminal escapes.
	if strings.Contains(err.Error(), "nope") {
		t.Errorf("error %q contains the response body", err.Error())
	}
	if up.called {
		t.Error("uploader should not have been called on non-2xx response")
	}
}

// --------------------------------------------------------------------------
// TestRun_keyOverrideIsVerbatim
// --------------------------------------------------------------------------

func TestRun_keyOverrideIsVerbatim(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Content-Disposition", `attachment; filename="ignored.zip"`)
		return &http.Response{
			StatusCode:    http.StatusOK,
			Body:          io.NopCloser(strings.NewReader("data")),
			Header:        h,
			ContentLength: 4,
		}, nil
	})

	up := &fakeUploader{}
	const wantKey = "custom/path/thing.zip"
	_, err := Run(context.Background(), up, Options{
		URL:        "https://cdn.example.com/whatever.bin",
		Bucket:     "b",
		Key:        wantKey, // no trailing slash — verbatim
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if up.key != wantKey {
		t.Errorf("uploader key = %q; want %q", up.key, wantKey)
	}
}

// --------------------------------------------------------------------------
// TestRun_progressCallbackFires
// --------------------------------------------------------------------------

func TestRun_progressCallbackFires(t *testing.T) {
	const payloadSize = 64 * 1024 // 64 KiB
	payload := bytes.Repeat([]byte("p"), payloadSize)

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Body:          io.NopCloser(bytes.NewReader(payload)),
			Header:        make(http.Header),
			ContentLength: int64(payloadSize),
		}, nil
	})

	var events []Progress
	up := &fakeUploader{}
	_, err := Run(context.Background(), up, Options{
		URL:    "https://cdn.example.com/big.bin",
		Bucket: "b",
		Key:    "big.bin",
		Progress: func(p Progress) {
			events = append(events, p)
		},
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	// Must have at least one "uploading" event with BytesDone > 0.
	hasUploading := false
	for _, e := range events {
		if e.Phase == "uploading" && e.BytesDone > 0 {
			hasUploading = true
			break
		}
	}
	if !hasUploading {
		t.Errorf("no uploading progress event with BytesDone > 0; got events: %+v", events)
	}

	// Last event must be "done".
	if len(events) == 0 {
		t.Fatal("no progress events received")
	}
	last := events[len(events)-1]
	if last.Phase != "done" {
		t.Errorf("last event phase = %q; want %q", last.Phase, "done")
	}
}

// Progress names the part size the uploader reads before it sends, and
// says when the source has ended, so a caller can tell a stalled source
// (mid-part, source still open) from parts being sent (#114).
func TestRun_progressReportsPartSizeAndSourceEnd(t *testing.T) {
	payload := bytes.Repeat([]byte("p"), 64*1024)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(payload)),
			Header:     make(http.Header),
			// No Content-Length: the end of the source is known only from EOF.
			ContentLength: -1,
		}, nil
	})
	var events []Progress
	up := &fakeUploader{}
	_, err := Run(context.Background(), up, Options{
		URL:        "https://cdn.example.com/big.bin",
		Bucket:     "b",
		Key:        "big.bin",
		Progress:   func(p Progress) { events = append(events, p) },
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	var reads, ended int
	for _, e := range events {
		if e.Phase != "uploading" {
			continue
		}
		reads++
		if e.PartSize != up.partSize {
			t.Fatalf("event PartSize = %d; uploader part size %d", e.PartSize, up.partSize)
		}
		if e.SourceDone {
			ended++
			if e.BytesDone != int64(len(payload)) {
				t.Fatalf("source end reported at %d of %d bytes", e.BytesDone, len(payload))
			}
		} else if ended > 0 {
			t.Fatalf("a read was reported after the source ended: %+v", events)
		}
	}
	if reads == 0 || ended != 1 {
		t.Fatalf("want read events and one source end; got %+v", events)
	}
}

// --------------------------------------------------------------------------
// TestRun_respectsCallerPartSize
// --------------------------------------------------------------------------

func TestRun_respectsCallerPartSize(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Body:          io.NopCloser(strings.NewReader("tiny")),
			Header:        make(http.Header),
			ContentLength: 4,
		}, nil
	})

	const wantPartSize = 99 << 20 // 99 MiB
	up := &fakeUploader{}
	_, err := Run(context.Background(), up, Options{
		URL:        "https://cdn.example.com/tiny.bin",
		Bucket:     "b",
		Key:        "tiny.bin",
		PartSize:   wantPartSize,
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if up.partSize != wantPartSize {
		t.Errorf("uploader partSize = %d; want %d", up.partSize, wantPartSize)
	}
}

// --------------------------------------------------------------------------
// TestRun_contextCancel
// --------------------------------------------------------------------------

func TestRun_contextCancel(t *testing.T) {
	// Use an already-cancelled context so the HTTP request is rejected
	// before any network I/O occurs.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		// Honour the context cancellation the same way real transports do.
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return makeResponse(http.StatusOK, "data", nil), nil
	})

	up := &fakeUploader{}
	_, err := Run(ctx, up, Options{
		URL:        "https://cdn.example.com/file.bin",
		Bucket:     "b",
		Key:        "file.bin",
		HTTPClient: &http.Client{Transport: rt},
	})

	if err == nil {
		t.Fatal("expected error for cancelled context, got nil")
	}
	if up.called {
		t.Error("uploader should not have been called when context is cancelled")
	}
}

// TestRun_sanitizesContentDispositionFilename asserts that a hostile
// Content-Disposition filename containing path components cannot steer the S3
// key outside the caller's intended prefix. path.Base must strip any directory
// component before the filename is appended to opt.Key; bare "." / ".." must
// fall through to the URL basename.
func TestRun_sanitizesContentDispositionFilename(t *testing.T) {
	cases := []struct {
		name           string
		headerFilename string
		wantKey        string
	}{
		{"traversal", `attachment; filename="../../../etc/passwd"`, "uploads/passwd"},
		{"absolute", `attachment; filename="/etc/passwd"`, "uploads/passwd"},
		{"dotdot_only", `attachment; filename=".."`, "uploads/file.bin"}, // falls through to URL basename
		{"dot_only", `attachment; filename="."`, "uploads/file.bin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := &fakeUploader{}
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				h := http.Header{}
				h.Set("Content-Disposition", tc.headerFilename)
				return makeResponse(http.StatusOK, "x", h), nil
			})
			_, err := Run(context.Background(), up, Options{
				URL:        "https://cdn.example.com/file.bin",
				Bucket:     "b",
				Key:        "uploads/",
				HTTPClient: &http.Client{Transport: rt},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if up.key != tc.wantKey {
				t.Errorf("key = %q; want %q", up.key, tc.wantKey)
			}
			// Guard: the key must never contain ".." as a path segment, which would
			// escape the caller's intended prefix when an S3 consumer resolves paths.
			for _, seg := range strings.Split(up.key, "/") {
				if seg == ".." {
					t.Errorf("key %q contains a %q path segment", up.key, "..")
				}
			}
		})
	}
}

// TestRun_refusesUnsafeDerivedName asserts that a server-chosen name holding
// control, invisible, text-direction or backslash characters is refused,
// not cleaned, because it would become the object key.
func TestRun_refusesUnsafeDerivedName(t *testing.T) {
	cases := map[string]struct{ header, url string }{
		"escape in filename*": {`attachment; filename*=UTF-8''%1b%5d0%3bPWNED%07report.pdf`, "https://cdn.example.com/d"},
		"CR in filename*":     {`attachment; filename*=UTF-8''evil.sh%0dnotes.txt`, "https://cdn.example.com/d"},
		"RLO in filename*":    {`attachment; filename*=UTF-8''invoice%E2%80%AEfdp.exe`, "https://cdn.example.com/d"},
		"C1 in filename*":     {`attachment; filename*=UTF-8''a%C2%9Bb`, "https://cdn.example.com/d"},
		"escape in URL path":  {"", "https://cdn.example.com/x/%1b%5b2Jevil.bin"},
		// U+2063 INVISIBLE SEPARATOR: shows as "invoice.pdf".
		"invisible in filename*": {`attachment; filename*=UTF-8''invoice%E2%81%A3.pdf`, "https://cdn.example.com/d"},
		"invisible in URL path":  {"", "https://cdn.example.com/x/invoice%E2%81%A3.pdf"},
		"tag rune in filename*":  {`attachment; filename*=UTF-8''invoice%F3%A0%81%81.pdf`, "https://cdn.example.com/d"},
		// A backslash is shown doubled, so the key would not read as given.
		"backslash in filename*": {`attachment; filename*=UTF-8''a%5Cb.pdf`, "https://cdn.example.com/d"},
		// Default-ignorable runes that are not format runes.
		"CGJ in filename*":           {`attachment; filename*=UTF-8''invoice%CD%8F.pdf`, "https://cdn.example.com/d"},
		"CGJ in URL path":            {"", "https://cdn.example.com/x/invoice%CD%8F.pdf"},
		"Hangul filler in filename*": {`attachment; filename*=UTF-8''invoice%E3%85%A4.pdf`, "https://cdn.example.com/d"},
		"VS16 after a letter":        {`attachment; filename*=UTF-8''invoice%EF%B8%8F.pdf`, "https://cdn.example.com/d"},
		"VS17 in filename*":          {`attachment; filename*=UTF-8''invoice%F3%A0%84%80.pdf`, "https://cdn.example.com/d"},
		"Mongolian FVS in filename*": {`attachment; filename*=UTF-8''invoice%E1%A0%8B.pdf`, "https://cdn.example.com/d"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			up := &fakeUploader{}
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				h := http.Header{}
				if tc.header != "" {
					h.Set("Content-Disposition", tc.header)
				}
				return makeResponse(http.StatusOK, "x", h), nil
			})
			_, err := Run(context.Background(), up, Options{URL: tc.url, Bucket: "b", Key: "uploads/", HTTPClient: &http.Client{Transport: rt}})
			if !errors.Is(err, ErrUnsafeSourceName) {
				t.Fatalf("err = %v, want ErrUnsafeSourceName", err)
			}
			if up.called {
				t.Fatal("uploader called with an unsafe name")
			}
		})
	}
}

// TestRun_pathlessURLNeedsAFilename asserts that a source URL with no path
// segment never becomes the object key. Its query can be a signature, and
// the key is printed and stored.
func TestRun_pathlessURLNeedsAFilename(t *testing.T) {
	for _, src := range []string{
		"https://example.com/?X-Amz-Signature=SECRET",
		"https://example.com?X-Amz-Signature=SECRET",
		"https://example.com//?X-Amz-Signature=SECRET",
		"https://example.com/a/..?X-Amz-Signature=SECRET",
		"https://example.com/.?X-Amz-Signature=SECRET",
	} {
		for _, key := range []string{"", "in/"} {
			t.Run(src+" key="+key, func(t *testing.T) {
				up := &fakeUploader{}
				rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
					return makeResponse(http.StatusOK, "x", nil), nil
				})
				_, err := Run(context.Background(), up, Options{URL: src, Bucket: "b", Key: key, HTTPClient: &http.Client{Transport: rt}})
				if err == nil || !strings.Contains(err.Error(), "source has no filename") {
					t.Fatalf("err = %v, want the no-filename error", err)
				}
				if strings.Contains(err.Error(), "SECRET") {
					t.Fatalf("error shows the URL query: %v", err)
				}
				if up.called {
					t.Fatalf("uploader called with key %q", up.key)
				}
			})
		}
	}
}

func TestLastPathSegment(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/dir/file.bin?sig=1": "file.bin",
		"https://example.com/dir/":               "dir",
		"https://example.com/?sig=SECRET":        "",
		"https://example.com":                    "",
		"https://example.com/a/..":               "",
		"https://example.com/.":                  "",
		"://bad url?sig=SECRET":                  "",
	} {
		if got := lastPathSegment(in); got != want {
			t.Errorf("lastPathSegment(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestDeriveKeyRefusesDefaultIgnorableNames checks the exploit cases at the
// function that builds the key.
func TestDeriveKeyRefusesDefaultIgnorableNames(t *testing.T) {
	for _, name := range []string{"invoice\u034f.pdf", "invoice\u3164.pdf", "invoice\ufe0f.pdf", "invoice\U000e0100.pdf", "invoice\u17b4.pdf"} {
		if !unsafeName(name) {
			t.Errorf("unsafeName(%q) = false", name)
		}
		if _, err := deriveKey("in/", `attachment; filename="`+name+`"`, "", "https://cdn.example.com/d"); !errors.Is(err, ErrUnsafeSourceName) {
			t.Errorf("deriveKey(%q) err = %v, want ErrUnsafeSourceName", name, err)
		}
	}
	if unsafeName("\u2764\ufe0f.png") {
		t.Error("unsafeName refused a heart emoji with its variation selector")
	}
}

// TestRun_keepsPersianNameWithZWNJ checks that an ordinary Persian name,
// which needs ZWNJ, is still taken from the source.
func TestRun_keepsPersianNameWithZWNJ(t *testing.T) {
	up := &fakeUploader{}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Content-Disposition", `attachment; filename*=UTF-8''%D9%85%DB%8C%E2%80%8C%D8%AE.pdf`)
		return makeResponse(http.StatusOK, "x", h), nil
	})
	if _, err := Run(context.Background(), up, Options{URL: "https://cdn.example.com/d", Bucket: "b", Key: "in/", HTTPClient: &http.Client{Transport: rt}}); err != nil {
		t.Fatal(err)
	}
	if want := "in/\u0645\u06cc\u200c\u062e.pdf"; up.key != want {
		t.Fatalf("key = %q, want %q", up.key, want)
	}
	for _, name := range []string{"in\u200bvoice.pdf", "in\u200dvoice.pdf", "in\u200cvoice.pdf"} {
		if !unsafeName(name) {
			t.Errorf("unsafeName(%q) = false", name)
		}
	}
}

// TestRun_weTransferShortLinkTokenIsNotAKey checks that a we.tl short
// link's token, which is the whole secret, never becomes the object key.
// The name must come from the response or from the user.
func TestRun_weTransferShortLinkTokenIsNotAKey(t *testing.T) {
	for _, src := range []string{"https://we.tl/t-SecretToken", "https://WE.TL/t-SecretToken", "https://we.tl./t-SecretToken",
		// Go dials fullwidth hosts as their ASCII form; any non-ASCII host
		// is treated as one whose path may be secret.
		"https://ｗｅ.ｔｌ/t-SecretToken", "https://ｗｅｔｒａｎｓｆｅｒ.com/downloads/ID/SecretToken"} {
		for _, key := range []string{"", "in/"} {
			t.Run(src+" key="+key, func(t *testing.T) {
				up := &fakeUploader{}
				rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
					return makeResponse(http.StatusOK, "x", nil), nil
				})
				_, err := Run(context.Background(), up, Options{URL: src, Bucket: "b", Key: key, HTTPClient: &http.Client{Transport: rt}})
				if err == nil || !strings.Contains(err.Error(), "source has no filename") {
					t.Fatalf("err = %v, want the no-filename error (key %q)", err, up.key)
				}
				if strings.Contains(err.Error(), "SecretToken") || up.called {
					t.Fatalf("token leaked: err = %v, uploaded = %v", err, up.called)
				}
			})
		}
	}
	// The response's file name, or an explicit key, still works.
	up := &fakeUploader{}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Content-Disposition", `attachment; filename="photos.zip"`)
		return makeResponse(http.StatusOK, "x", h), nil
	})
	if _, err := Run(context.Background(), up, Options{URL: "https://we.tl/t-SecretToken", Bucket: "b", Key: "in/", HTTPClient: &http.Client{Transport: rt}}); err != nil || up.key != "in/photos.zip" {
		t.Fatalf("err = %v, key = %q, want in/photos.zip", err, up.key)
	}
}

// The refusal names every kind of character unsafeName refuses, so the
// user can see why a name with, say, a backslash was not used.
func TestErrUnsafeSourceNameNamesEveryRefusedKind(t *testing.T) {
	for _, word := range []string{"control", "invisible", "text-direction", "backslash", "invalid UTF-8", "destination key"} {
		if !strings.Contains(ErrUnsafeSourceName.Error(), word) {
			t.Errorf("ErrUnsafeSourceName = %q, missing %q", ErrUnsafeSourceName, word)
		}
	}
}
