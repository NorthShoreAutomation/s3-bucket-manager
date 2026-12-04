package aws

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/dcorbell/s3m/internal/awstest"
)

// TestCredentialProcessMayPromptOutsideTheTUI pins today's CLI behaviour:
// the helper reads the terminal, so it can prompt.
func TestCredentialProcessMayPromptOutsideTheTUI(t *testing.T) {
	marker := awstest.CredentialProcessConfig(t, "")
	awstest.FakeTerminal(t, "123456\n")
	c, _, err := configuredClient(context.Background(), "prompt", "")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := c.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatalf("helper failed: %v", err)
	}
	if creds.AccessKeyID != awstest.HelperKey {
		t.Fatalf("got key %q", creds.AccessKeyID)
	}
	if got := awstest.HelperSaw(t, marker); got != "read:123456" {
		t.Fatalf("helper saw %q, want the typed code", got)
	}
}

// TestDetachedCredentialProcessNeverReadsTheTerminal: once the TUI owns
// the terminal, a helper gets no input, even for a client built before
// (the startup client), and its failure names the profile. Issue #112.
func TestDetachedCredentialProcessNeverReadsTheTerminal(t *testing.T) {
	marker := awstest.CredentialProcessConfig(t, "")
	awstest.FakeTerminal(t, "123456\n")
	c, _, err := configuredClient(context.Background(), "prompt", "")
	if err != nil {
		t.Fatal(err)
	}

	terminal, restore, err := DetachCredentialProcesses()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if terminal == nil || terminal == os.Stdin {
		t.Fatal("DetachCredentialProcesses did not return the terminal")
	}

	_, err = c.STS.GetCallerIdentity(context.Background(), &sts.GetCallerIdentityInput{})
	if err == nil {
		t.Fatal("a helper that needs input succeeded without any")
	}
	if got := awstest.HelperSaw(t, marker); got != "no-input" {
		t.Fatalf("helper saw %q: it read the terminal", got)
	}
	var cp *CredentialProcessError
	if !errors.As(err, &cp) {
		t.Fatalf("error %T is not a CredentialProcessError: %v", err, err)
	}
	if cp.Profile != "prompt" {
		t.Fatalf("error names profile %q", cp.Profile)
	}

	// The code is still there for the TUI to read.
	buf := make([]byte, 16)
	n, _ := terminal.Read(buf)
	if string(buf[:n]) != "123456\n" {
		t.Fatalf("terminal input was consumed: %q left", buf[:n])
	}
}

// TestDetachedCredentialProcessAsRoleSource: a role whose source profile
// runs the helper gets the same treatment.
func TestDetachedCredentialProcessAsRoleSource(t *testing.T) {
	marker := awstest.CredentialProcessConfig(t,
		"[profile chained]\nregion = us-east-1\nrole_arn = arn:aws:iam::123456789012:role/example\nsource_profile = prompt\n")
	awstest.FakeTerminal(t, "123456\n")
	_, restore, err := DetachCredentialProcesses()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	c, _, err := configuredClient(context.Background(), "chained", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.STS.GetCallerIdentity(context.Background(), &sts.GetCallerIdentityInput{})
	if got := awstest.HelperSaw(t, marker); got != "no-input" {
		t.Fatalf("helper saw %q: it read the terminal", got)
	}
	var cp *CredentialProcessError
	if !errors.As(err, &cp) || cp.Profile != "chained" {
		t.Fatalf("error does not name the profile: %v", err)
	}
}

// TestDetachedCredentialProcessWithoutInputStillWorks: a helper that needs
// no input signs in as before.
func TestDetachedCredentialProcessWithoutInputStillWorks(t *testing.T) {
	awstest.CredentialProcessConfig(t, "")
	awstest.FakeTerminal(t, "")
	_, restore, err := DetachCredentialProcesses()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	c, _, err := configuredClient(context.Background(), "quiet", "")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := c.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatalf("helper failed: %v", err)
	}
	if creds.AccessKeyID != awstest.HelperKey {
		t.Fatalf("got key %q", creds.AccessKeyID)
	}
}

// TestRestoreGivesTheTerminalBack: after restore, helpers read os.Stdin
// again and errors are the SDK's own.
func TestRestoreGivesTheTerminalBack(t *testing.T) {
	marker := awstest.CredentialProcessConfig(t, "")
	awstest.FakeTerminal(t, "")
	saved := os.Stdin
	_, restore, err := DetachCredentialProcesses()
	if err != nil {
		t.Fatal(err)
	}
	restore()
	if os.Stdin != saved {
		t.Fatal("restore did not put os.Stdin back")
	}
	c, _, err := configuredClient(context.Background(), "prompt", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Credentials.Retrieve(context.Background())
	var cp *CredentialProcessError
	if err == nil || errors.As(err, &cp) {
		t.Fatalf("after restore: %v", err)
	}
	if got := awstest.HelperSaw(t, marker); got != "no-input" {
		t.Fatalf("helper saw %q", got)
	}
}

// TestNoDetachWhereUnsupported: on Windows Bubble Tea reads console events
// (resizes) only from the handle that is os.Stdin, so there stdin and
// stderr are left alone and no terminal is returned.
func TestNoDetachWhereUnsupported(t *testing.T) {
	saved := detachSupported
	detachSupported = false
	t.Cleanup(func() { detachSupported = saved })
	stdin, stderr := os.Stdin, os.Stderr
	terminal, restore, err := DetachCredentialProcesses()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if terminal != nil || os.Stdin != stdin || os.Stderr != stderr || processDetached.Load() {
		t.Fatal("detached where it is not supported")
	}
}
