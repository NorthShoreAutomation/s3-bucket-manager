package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Exercise real credential resolution without using the host's sessions.
func ssoConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN"} {
		t.Setenv(key, "")
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "absent"))
	path := filepath.Join(dir, "config")
	t.Setenv("AWS_CONFIG_FILE", path)
	if err := os.WriteFile(path, []byte(`
[sso-session office]
sso_start_url = https://example.awsapps.com/start
sso_region = us-west-2
[default]
region = us-west-2
sso_session = office
sso_account_id = 111122223333
sso_role_name = Admin
[profile work]
region = us-west-2
sso_session = office
sso_account_id = 111122223333
sso_role_name = Reader
[profile prod]
region = us-east-1
role_arn = arn:aws:iam::222233334444:role/Production
source_profile = work
[profile legacy]
region = us-west-2
sso_start_url = https://example.awsapps.com/start
sso_region = us-west-2
sso_account_id = 111122223333
sso_role_name = Dev
`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSSOLoginHintUsesSourceProfile(t *testing.T) {
	ssoConfig(t)
	// No executable is available. Commands must never try to sign in.
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		profile, env, want string
	}{
		{"", "", "default"},
		{"", "work", "work"},
		{"prod", "legacy", "work"},
		{"legacy", "", "legacy"},
	} {
		resetCLIGlobals()
		t.Setenv("AWS_PROFILE", tc.env)
		root := newTestRoot()
		input := strings.NewReader("y\n")
		root.SetIn(input)
		var out, stderr bytes.Buffer
		code := execute(root, []string{"--profile", tc.profile, "--json", "bucket", "list"}, &out, &stderr)
		if code != 1 || out.Len() != 0 || input.Len() != 2 ||
			!strings.Contains(stderr.String(), "aws sso login --profile "+tc.want) ||
			strings.Contains(stderr.String(), "cache/") {
			t.Errorf("%+v: exit %d, stdout %q, stderr %q", tc, code, out.String(), stderr.String())
		}
	}
	resetCLIGlobals()
}

func TestExpiredSSOAtDashboardStartupWithPipedInput(t *testing.T) {
	ssoConfig(t)
	path, err := ssocreds.StandardCachedTokenFilepath("office")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"accessToken":"expired-test-value","expiresAt":"2000-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	resetCLIGlobals()
	t.Cleanup(resetCLIGlobals)
	input := strings.NewReader("y\n")
	rootCmd.SetIn(input)
	t.Cleanup(func() { rootCmd.SetIn(nil) })
	var out, stderr bytes.Buffer
	code := execute(rootCmd, []string{"--profile", "prod"}, &out, &stderr)
	if code != 1 || input.Len() != 2 || out.Len() != 0 ||
		!strings.Contains(stderr.String(), "aws sso login --profile work") || strings.Contains(stderr.String(), "[y/N]") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
}

func TestDashboardSSOLogin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake aws executable needs sh")
	}
	prev := runTUI
	t.Cleanup(func() { runTUI = prev; resetCLIGlobals() })
	loginErr := &awsClient.SSOLoginRequired{Profile: "work", Err: errors.New("expired")}
	for _, tc := range []struct {
		name, input                 string
		first, retry                error
		json, missing, failed, pick bool
		wantLogin, wantRetry        bool
		wantError                   string
	}{
		{name: "accept", input: "y\n", first: loginErr, wantLogin: true, wantRetry: true},
		{name: "retry selected role", pick: true, input: "y\n", first: loginErr, wantLogin: true, wantRetry: true},
		{name: "retry fails", input: "Y\n", first: loginErr, retry: loginErr, wantLogin: true, wantRetry: true, wantError: "aws sso login --profile work"},
		{name: "decline", input: "n\n", first: loginErr, wantError: "aws sso login --profile work"},
		{name: "no answer", first: loginErr, wantError: "aws sso login --profile work"},
		{name: "json", input: "y\n", json: true, first: loginErr, wantError: "aws sso login --profile work"},
		{name: "missing CLI", input: "y\n", first: loginErr, missing: true, wantError: "AWS CLI"},
		{name: "CLI failed", input: "y\n", first: loginErr, failed: true, wantLogin: true, wantError: "sign-in failed"},
		{name: "other failure", input: "y\n", first: errors.New("connection refused"), wantError: "connection refused"},
		{name: "already signed in", input: "y\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			marker := filepath.Join(dir, "calls")
			t.Setenv("CALLS", marker)
			if !tc.missing {
				script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$CALLS\"\n"
				if tc.failed {
					script += "exit 1\n"
				}
				if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			profile, region, bucket, noProbe, jsonOut = "prod", "us-east-1", "demo", true, tc.json
			cmd := &cobra.Command{}
			cmd.SetIn(strings.NewReader(tc.input))
			if tc.pick {
				ssoConfig(t)
				t.Setenv("XDG_CONFIG_HOME", dir)
				profile = ""
				cmd.SetIn(strings.NewReader("\x1b[B\x1b[B\r")) // default, legacy, prod
			}
			attempts := 0
			runTUI = func(p, r, b string, skip bool) error {
				attempts++
				if p != "prod" || r != "us-east-1" || b != "demo" || !skip || attempts > 2 {
					t.Fatalf("unexpected startup %d: %q %q %q %t", attempts, p, r, b, skip)
				}
				if attempts == 1 {
					if tc.pick {
						// Supply the answer only after the picker releases the terminal.
						cmd.SetIn(strings.NewReader(tc.input))
					}
					return tc.first
				}
				return tc.retry
			}
			cmd.SetContext(t.Context())
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			err := startDashboard(cmd, true)
			if (err != nil) != (tc.wantError != "") || !strings.Contains(cliMessage(err), tc.wantError) {
				t.Fatalf("got %v, wanted %q", err, tc.wantError)
			}
			wantPrompt := tc.first == loginErr && !tc.json
			if strings.Contains(stderr.String(), "[y/N]") != wantPrompt || strings.Count(stderr.String(), "[y/N]") > 1 ||
				(wantPrompt && !strings.Contains(stderr.String(), "work")) || (attempts == 2) != tc.wantRetry {
				t.Errorf("prompt %q, attempts %d", stderr.String(), attempts)
			}
			got, readErr := os.ReadFile(marker)
			if tc.wantLogin && string(got) != "sso\nlogin\n--profile\nwork\n" || !tc.wantLogin && !os.IsNotExist(readErr) {
				t.Errorf("login args %q, read error %v", got, readErr)
			}
		})
	}
}
