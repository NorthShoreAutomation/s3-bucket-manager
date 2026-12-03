package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestErrorDetailsSaysWhatToDoPerKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"denied", awstest.Denied("S3", "PutObject", "s3:PutObject"), []string{"WHAT HAPPENED", "WHY", "No identity-based policy allows s3:PutObject", "WHAT YOU CAN DO", "Ask an admin to allow s3:PutObject (Read + Write) on example-bucket.", "switch to a profile that can (p)"}},
		{"credentials", awstest.APIErr("S3", "ListObjectsV2", "ExpiredToken", "The provided token has expired."), []string{"WHAT YOU CAN DO", "Switch to another profile (p)", "renew the SSO session"}},
		{"wrong region", awstest.Err("S3", "ListObjectsV2", 301, "PermanentRedirect", "moved"), []string{"WHAT YOU CAN DO", "different region"}},
		{"throttled", awstest.Err("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate."), []string{"Wait a moment, then press r."}},
		{"precondition", awstest.Err("S3", "PutObject", 412, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold"), []string{"changed since you looked", "press r to refresh"}},
		{"other", errors.New("dial tcp: lookup s3.amazonaws.com: no such host"), []string{"Check your network connection, then press r."}},
	} {
		text := errorDetails(tc.err)
		flat := strings.Join(strings.Fields(text), " ")
		for _, want := range tc.want {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: missing %q:\n%s", tc.name, want, text)
			}
		}
		if strings.Contains(text, "--") || strings.Contains(text, "*smithy") || strings.Contains(text, "*errors") || strings.Contains(text, "*http") || strings.Contains(text, "Error chain") {
			t.Errorf("%s: Go type names or chain in the view:\n%s", tc.name, text)
		}
	}
}

func TestErrorDetailsTechnicalRowsOmitEmptyValues(t *testing.T) {
	text := strings.Join(strings.Fields(errorDetails(awstest.Denied("S3", "PutObject", "s3:PutObject"))), " ")
	for _, want := range []string{"TECHNICAL", "Service", "S3", "Operation", "PutObject", "Action", "Resource", "arn:aws:s3:::example-bucket", "AccessDenied (HTTP 403)", "Request ID " + awstest.RequestID, "FULL MESSAGE"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	other := errorDetails(errors.New("boom"))
	for _, absent := range []string{"Service", "Request ID", "Resource", " -\n", ": -"} {
		if strings.Contains(other, absent) {
			t.Fatalf("empty field %q shown:\n%s", absent, other)
		}
	}
}

func TestErrorDetailsCleansHostileText(t *testing.T) {
	text := errorDetails(awstest.Err("S3", "GetObject", 500, "Internal\x1b[2JError", "bad \x1b]0;title\x07 message"))
	if strings.ContainsAny(text, "\x1b\x07") {
		t.Fatalf("raw control bytes: %q", text)
	}
	view := newErrorDetails(awstest.Err("S3", "GetObject", 500, "Internal\x1b[2JError", "bad \x1b]0;title\x07 message")).render("", 100, 30)
	if strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x07") {
		t.Fatalf("raw control bytes in view: %q", view)
	}
}

func TestErrorDetailsViewFitsAndScrolls(t *testing.T) {
	err := awstest.Denied("S3", "PutObject", "s3:PutObject")
	for _, size := range [][2]int{{60, 12}, {100, 30}, {160, 45}} {
		v := newErrorDetails(err)
		view := v.render(strings.Repeat("\n", size[1]-1), size[0], size[1])
		lines := strings.Split(view, "\n")
		if len(lines) > size[1] {
			t.Fatalf("%v: %d lines", size, len(lines))
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > size[0] {
				t.Fatalf("%v: line %d wide: %q", size, w, ansi.Strip(line))
			}
		}
		plain := ansi.Strip(view)
		if !strings.Contains(plain, "Error details") || !strings.Contains(plain, "c copy") || !strings.Contains(plain, "Esc close") {
			t.Fatalf("%v: frame:\n%s", size, plain)
		}
	}
	v := newErrorDetails(err)
	first := ansi.Strip(v.render("", 60, 12))
	for _, k := range []tea.KeyMsg{key("down"), key("j"), key("pgdown")} {
		v.handleKey(k)
	}
	if after := ansi.Strip(v.render("", 60, 12)); after == first || !strings.Contains(first, "WHAT HAPPENED") || strings.Contains(after, "WHAT HAPPENED") {
		t.Fatalf("did not scroll:\n%s\n---\n%s", first, after)
	}
	v.handleKey(key("pgup"))
	v.handleKey(key("k"))
	v.handleKey(key("up"))
	if ansi.Strip(v.render("", 60, 12)) != first {
		t.Fatal("did not scroll back")
	}
	if closed := v.handleKey(key("esc")); !closed {
		t.Fatal("Esc did not close")
	}
}

func TestErrorDetailsCopiesPlainText(t *testing.T) {
	var copied string
	old := copyDetails
	copyDetails = func(s string) error { copied = s; return nil }
	defer func() { copyDetails = old }()
	withColorProfile(t, termenv.TrueColor)
	v := newErrorDetails(awstest.Denied("S3", "PutObject", "s3:PutObject"))
	v.handleKey(key("c"))
	if copied == "" || strings.Contains(copied, "\x1b") || !strings.Contains(copied, "WHAT YOU CAN DO") || !strings.Contains(copied, awstest.RequestID) {
		t.Fatalf("copied %q", copied)
	}
	if !strings.Contains(ansi.Strip(v.render("", 100, 30)), "Copied error details.") {
		t.Fatal("no copy confirmation")
	}
}

func TestErrorDetailsBorderColourFollowsKind(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	red := newErrorDetails(awstest.Denied("S3", "PutObject", "s3:PutObject")).render("", 100, 30)
	amber := newErrorDetails(awstest.Err("S3", "PutObject", 503, "SlowDown", "slow down")).render("", 100, 30)
	if !strings.Contains(red, noticeBorderStyle.Render("╭─")) || !strings.Contains(amber, warnBorderStyle.Render("╭─")) {
		t.Fatal("border colours")
	}
}

// S3 errors carry a host ID: the details show it, and nothing else does.
func TestS3HostIDShowsOnlyInTheDetails(t *testing.T) {
	err := awstest.Denied("S3", "GetObject", "s3:GetObject")
	raw := err.Error()
	if !strings.Contains(raw, "HostID: "+awstest.HostID+",") {
		t.Fatalf("the fixture lacks the SDK's host ID: %s", raw)
	}
	flat := strings.Join(strings.Fields(errorDetails(err)), " ")
	if !strings.Contains(flat, "Host ID "+awstest.HostID) {
		t.Fatalf("details lack the Host ID row:\n%s", errorDetails(err))
	}
	for name, text := range map[string]string{"Line": plainErrorLine(err), "Message": awsMessage(err), "errorLine": errorLine(err)} {
		if strings.Contains(text, "HostID") || strings.Contains(text, awstest.HostID) || strings.Contains(text, awstest.RequestID) {
			t.Errorf("%s keeps an identifier: %q", name, text)
		}
	}
}

// The details' full message keeps the whole cause, but not its request ID,
// host ID, ARNs or account IDs.
func TestErrorDetailsFullMessageHasNoIdentifiers(t *testing.T) {
	err := awstest.Err("S3", "GetObject", 403, "AccessDenied",
		"User: arn:aws:iam::123456789012:user/alice is not authorized via myap-123456789012.s3-accesspoint.us-east-1.amazonaws.com for account 123456789012",
		awstest.WithRequestID(awstest.RequestID), awstest.WithHostID(awstest.HostID))
	var full string
	for _, b := range detailBlocks(err) {
		if b.title == "Full message" {
			full = strings.Join(b.lines, "\n")
		}
	}
	if full == "" {
		t.Fatal("no full message block")
	}
	for _, absent := range []string{"123456789012", "arn:aws", "user/alice", awstest.RequestID, awstest.HostID, "RequestID", "HostID"} {
		if strings.Contains(full, absent) {
			t.Errorf("full message shows %q: %s", absent, full)
		}
	}
	for _, want := range []string{"operation error S3: GetObject", "StatusCode: 403", "api error AccessDenied", "is not authorized via myap-<account>.s3-accesspoint.us-east-1.amazonaws.com for account <account>"} {
		if !strings.Contains(full, want) {
			t.Errorf("full message lost %q: %s", want, full)
		}
	}
}
