package cmd

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/safetext"
)

// hostile holds the escape sequences and invisible runes an object key,
// a server file name or an error message could carry.
var hostile = "evil" + string(rune(0x202e)) + "txt.sh\x1b]52;c;ZXZpbA==\x07\x1b[2J\rnotes.txt\n" + string(rune(0x9b)) + "2J" + string(rune(0x2066))

// assertTerminalSafe fails when out holds a rune that could drive the
// terminal. Newlines between lines of output are allowed.
func assertTerminalSafe(t *testing.T, label, out string) {
	t.Helper()
	// s3m's own progress redraw: carriage return and erase line.
	out = strings.ReplaceAll(out, "\r\x1b[K", "")
	for _, r := range out {
		if r != '\n' && safetext.Unsafe(r) {
			t.Fatalf("%s contains %U:\n%q", label, r, out)
		}
	}
}

func TestListingsEscapeHostileNames(t *testing.T) {
	var out, warn bytes.Buffer
	if err := writePrefixAccess(&out, &warn, []model.PrefixAccess{{Prefix: hostile + "/", Known: true}}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketList(&out, []bucketListEntry{{Bucket: model.Bucket{Name: hostile, Region: "us-east-1"}}}, false); err != nil {
		t.Fatal(err)
	}
	if err := writeUserList(&out, &warn, []model.User{{Name: hostile}}, nil, false); err != nil {
		t.Fatal(err)
	}
	assertTerminalSafe(t, "listing", out.String()+warn.String())
	if !strings.Contains(out.String(), `\x1b]52`) || !strings.Contains(out.String(), `\rnotes.txt`) {
		t.Fatalf("hostile runes should show as visible escapes:\n%s", out.String())
	}
}

func TestReportErrorEscapesHostileText(t *testing.T) {
	var out bytes.Buffer
	cause := errors.New("raw cause " + hostile)
	reportError(&out, nil, &runError{err: &cliError{msg: "message " + hostile, hint: "hint " + hostile, err: cause}}, true)
	reportError(&out, nil, &runError{err: errors.New("plain " + hostile)}, true)
	reportError(&out, &cobra.Command{Use: "x"}, errors.New("usage "+hostile), false)
	assertTerminalSafe(t, "error output", out.String())
}

func TestHTTPCopyRefusesHostileServerFileName(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"content-disposition": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''%1b%5d0%3bPWNED%07%1b%5b2Jreport.pdf`)
			_, _ = w.Write([]byte("hello"))
		},
		"bidi": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''invoice%E2%80%AEfdp.exe`)
			_, _ = w.Write([]byte("hello"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler)
			defer srv.Close()
			fake := &cliS3{location: "eu-west-2"}
			code, stdout, stderr := runCmd(t, cliRun{s3: fake}, httpCopyLocal(srv.URL+"/download", "s3://example-bucket/dir/")...)
			if code == 0 || fake.put != nil {
				t.Fatalf("hostile file name was accepted: code %d put %+v", code, fake.put)
			}
			if !strings.Contains(stderr, "explicit destination key") {
				t.Fatalf("stderr should ask for an explicit key:\n%s", stderr)
			}
			assertTerminalSafe(t, "output", stdout+stderr)
		})
	}
}

func TestHTTPCopyRefusesHostileURLPathName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hello")) }))
	defer srv.Close()
	fake := &cliS3{location: "eu-west-2"}
	code, stdout, stderr := runCmd(t, cliRun{s3: fake}, httpCopyLocal(srv.URL+"/x/%1b%5b2Jevil.bin", "s3://example-bucket/dir/")...)
	if code == 0 || fake.put != nil {
		t.Fatalf("hostile path name was accepted: code %d", code)
	}
	assertTerminalSafe(t, "output", stdout+stderr)
}

func TestHTTPCopyExplicitKeyIgnoresHostileServerName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''%1b%5b2Jreport.pdf`)
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	fake := &cliS3{location: "eu-west-2"}
	code, stdout, stderr := runCmd(t, cliRun{s3: fake}, httpCopyLocal(srv.URL+"/download", "s3://example-bucket/dir/report.pdf")...)
	if code != 0 || fake.put == nil || *fake.put.Key != "dir/report.pdf" {
		t.Fatalf("code %d stderr %s", code, stderr)
	}
	assertTerminalSafe(t, "output", stdout+stderr)
}

func TestHTTPCopyErrorOmitsServerBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("body-marker \x1b]52;c;ZXZpbA==\x07"))
	}))
	defer srv.Close()
	code, stdout, stderr := runCmd(t, cliRun{s3: &cliS3{location: "eu-west-2"}}, httpCopyLocal(srv.URL+"/f", "s3://example-bucket/f")...)
	if code == 0 {
		t.Fatal("403 must fail")
	}
	if strings.Contains(stderr, "body-marker") {
		t.Fatalf("server body reached the terminal:\n%s", stderr)
	}
	if !strings.Contains(stderr, "403") || !strings.Contains(stderr, "text/html") {
		t.Fatalf("status and content type expected:\n%s", stderr)
	}
	assertTerminalSafe(t, "output", stdout+stderr)
}

// httpCopyLocal is an http-copy invocation for a source on a loopback
// test server, which needs --allow-private-network.
func httpCopyLocal(args ...string) []string {
	return append([]string{"http-copy", "--allow-private-network"}, args...)
}

// A URL quoted in an error is escaped once, where the error is printed:
// a zero width space in the host shows as \u200b, not \\u200b.
func TestHTTPCopyErrorEscapesURLOnce(t *testing.T) {
	src := "https://a" + string(rune(0x200b)) + ".wetransfer.com/not-a-share"
	code, stdout, stderr := runCmd(t, cliRun{s3: &cliS3{location: "eu-west-2"}}, "http-copy", src, "s3://example-bucket/f")
	if code == 0 {
		t.Fatal("a malformed WeTransfer link must fail")
	}
	if strings.Count(stderr, `\u200b`) != 1 || strings.Contains(stderr, `\\u200b`) {
		t.Fatalf("want the ZWSP escaped exactly once:\n%s", stderr)
	}
	assertTerminalSafe(t, "output", stdout+stderr)
}
