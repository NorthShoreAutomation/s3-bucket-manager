package cmd

import (
	"strings"
	"testing"
)

func TestHTTPCopyRefusesPrivateSourceByDefault(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCLI(t, fake, "http-copy", sourceServer(t), "s3://b/dir/file.txt")
	if code == 0 || fake.put != nil {
		t.Fatalf("loopback source was fetched: code %d", code)
	}
	if !strings.Contains(stderr, "private, loopback or link-local") || !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, "--allow-private-network") {
		t.Fatalf("stderr:\n%s", stderr)
	}
}

func TestHTTPCopyAllowPrivateNetworkFetchesLocalSource(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", sourceServer(t), "s3://b/dir/file.txt")
	if code != 0 || fake.putBody != "hello" {
		t.Fatalf("code %d body %q: %s", code, fake.putBody, stderr)
	}
}
