package tui

import (
	"context"
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

// TestTUICredentialProcessNeverReadsTheTerminal: with the TUI running,
// switching to a profile whose credential_process prompts runs the helper
// with no input, even though a code is waiting on the terminal, and the
// dialog shows a plain error naming the profile. Issue #112.
func TestTUICredentialProcessNeverReadsTheTerminal(t *testing.T) {
	a, _, _ := profileApp(t)
	marker := awstest.CredentialProcessConfig(t, "")
	awstest.FakeTerminal(t, "123456\n")
	_, restore, err := detachTerminal()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()

	a.app.newClient = awsClient.NewClient
	a.app.profileInfo = func(context.Context, string) (awsClient.ProfileInfo, error) {
		return awsClient.ProfileInfo{Kind: awsClient.ProfileProcess, CredentialProcess: true}, nil
	}
	a.app.listProfiles = func() ([]string, error) { return []string{"default", "prompt"}, nil }
	a.feed(a.step(key("p")))
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "prompt" {
		a.feed(a.step(key("down")))
	}
	a.feed(a.step(key("enter")))

	if got := awstest.HelperSaw(t, marker); got != "no-input" {
		t.Fatalf("helper saw %q: it read the terminal", got)
	}
	d := profilesOf(a.app)
	if d == nil || d.err == nil {
		t.Fatalf("the switch did not fail:\n%s", a.view())
	}
	if !strings.Contains(a.view(), `Error: unable to get AWS account info: Profile "prompt"`) {
		t.Fatalf("dialog does not show the error:\n%s", a.view())
	}
	line := errorLine(d.err)
	for _, want := range []string{`Profile "prompt"`, "its credential_process failed while s3m was running and can't prompt here", "Refresh the credentials outside s3m (for example, aws sso login) and press r."} {
		if !strings.Contains(line, want) {
			t.Fatalf("error line %q lacks %q", line, want)
		}
	}
	for _, banned := range []string{"exit status", "process provider error"} {
		if strings.Contains(line, banned) {
			t.Fatalf("error line %q has %q", line, banned)
		}
	}
}
