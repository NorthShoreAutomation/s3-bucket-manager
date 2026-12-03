package awstest

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeHelper is a credential_process script. In "prompt" mode it asks for
// a code on stdin, as an MFA or SSO helper would: it records what it read
// in the marker file, and prints credentials only when it got a code. In
// "quiet" mode it needs no input and just prints credentials.
const fakeHelper = `#!/bin/sh
mode=$1
marker=$2
creds='{"Version":1,"AccessKeyId":"AKIAIOSFODNN7EXAMPLE","SecretAccessKey":"fake-secret"}'
if [ "$mode" = quiet ]; then
  echo "$creds"
  exit 0
fi
echo "MFA code:" >&2
if IFS= read -r code && [ -n "$code" ]; then
  echo "read:$code" > "$marker"
  echo "$creds"
  exit 0
fi
echo "no-input" > "$marker"
exit 1
`

// HelperKey is the access key ID the fake helper hands out.
const HelperKey = "AKIAIOSFODNN7EXAMPLE"

// CredentialProcessConfig writes shared config and credentials files in a
// temporary directory, points AWS_CONFIG_FILE and
// AWS_SHARED_CREDENTIALS_FILE at them and clears the variables that pick a
// profile or hold keys. Profile "prompt" runs a helper that needs a code
// on stdin, "quiet" one that needs none; extra is appended to the config.
// It returns the marker file where the helper records what it read
// (see HelperSaw). The helper is a shell script, so the test is skipped on
// Windows, where s3m does not detach helpers anyway.
func CredentialProcessConfig(t testing.TB, extra string) (marker string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake credential_process helper needs sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "helper.sh")
	marker = filepath.Join(dir, "marker")
	config := "[profile prompt]\nregion = us-east-1\ncredential_process = sh " + script + " prompt " + marker + "\n" +
		"[profile quiet]\nregion = us-east-1\ncredential_process = sh " + script + " quiet " + marker + "\n" + extra
	for name, content := range map[string]string{script: fakeHelper, filepath.Join(dir, "config"): config, filepath.Join(dir, "credentials"): ""} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	for _, name := range []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		t.Setenv(name, "")
	}
	return marker
}

// FakeTerminal makes os.Stdin a pipe holding typed, standing in for the
// terminal, until the test ends.
func FakeTerminal(t testing.TB, typed string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(typed); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	saved := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = saved
		_ = r.Close()
	})
}

// HelperSaw is what the prompting helper read: "read:<code>" when it got
// input, "no-input" when it got none.
func HelperSaw(t testing.TB, marker string) string {
	t.Helper()
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the helper did not run: %v", err)
	}
	return strings.TrimSpace(string(b))
}
