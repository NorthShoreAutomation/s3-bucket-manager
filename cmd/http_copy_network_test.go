package cmd

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestHTTPCopyRefusesPrivateSourceByDefault(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCmd(t, cliRun{s3: fake}, "http-copy", sourceServer(t), "s3://example-bucket/dir/file.txt")
	if code == 0 || fake.put != nil {
		t.Fatalf("loopback source was fetched: code %d", code)
	}
	if !strings.Contains(stderr, "private, loopback or link-local") || !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, "--allow-private-network") {
		t.Fatalf("stderr:\n%s", stderr)
	}
}

func TestHTTPCopyAllowPrivateNetworkFetchesLocalSource(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCmd(t, cliRun{s3: fake}, "http-copy", "--allow-private-network", sourceServer(t), "s3://example-bucket/dir/file.txt")
	if code != 0 || fake.putBody != "hello" {
		t.Fatalf("code %d body %q: %s", code, fake.putBody, stderr)
	}
}

// Signed queries and user info never reach the terminal, on success, on a
// failed source or with --debug.
func TestHTTPCopyRedactsSourceURL(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("hello"))
		}))
		u, _ := url.Parse(srv.URL)
		raw := "http://user:pass@" + u.Host + "/f.txt?X-Amz-Signature=SECRET&token=SECRET"
		_, stdout, stderr := runCmd(t, cliRun{s3: &cliS3{location: "eu-west-2"}}, "http-copy", "--debug", "--allow-private-network", raw, "s3://example-bucket/dir/f.txt")
		srv.Close()
		out := stdout + stderr
		if strings.Contains(out, "SECRET") || strings.Contains(out, "pass") {
			t.Fatalf("status %d: URL secrets reached the terminal:\n%s", status, out)
		}
		if status == http.StatusOK && !strings.Contains(out, "[resolving] http://"+u.Host+"/f.txt?…") {
			t.Fatalf("redacted source not shown:\n%s", out)
		}
	}
}

func TestHTTPCopyRedactsWeTransferHash(t *testing.T) {
	_, stdout, stderr := runCmd(t, cliRun{s3: &cliS3{location: "eu-west-2"}}, "http-copy", "--debug", "https://wetransfer.com/downloads/HASHSECRET", "s3://example-bucket/dir/")
	if out := stdout + stderr; strings.Contains(out, "HASHSECRET") {
		t.Fatalf("WeTransfer hash reached the terminal:\n%s", out)
	}
}

func TestHTTPCopyOverwriteNeedsExplicitKey(t *testing.T) {
	for _, dest := range []string{"s3://example-bucket/dir/", "s3://example-bucket/"} {
		fake := &cliS3{location: "eu-west-2"}
		code, _, stderr := runCmd(t, cliRun{s3: fake}, "http-copy", "--overwrite", "--allow-private-network", sourceServer(t), dest)
		if code == 0 || fake.put != nil || fake.headCalls != 0 {
			t.Fatalf("%s: code %d put %v", dest, code, fake.put)
		}
		if !strings.Contains(stderr, "--overwrite needs an explicit destination key") {
			t.Fatalf("stderr:\n%s", stderr)
		}
	}
}
