package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/smithy-go"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

func errtextDenied(op string) error {
	return &smithy.OperationError{ServiceID: "IAM", OperationName: op,
		Err: &smithy.GenericAPIError{Code: "AccessDenied", Message: "User: arn:aws:iam::123456789012:user/alice is not authorized"}}
}

// The policy refresh reports how far it got; the line must keep that.
func TestErrorLineKeepsRefreshProgress(t *testing.T) {
	err := fmt.Errorf("refresh stopped at user %q after %d updated: %w", "bob", 2, errtextDenied("PutUserPolicy"))
	line := errorLine(err)
	if !strings.Contains(line, `after 2 updated`) || !strings.Contains(line, "Grant user access not permitted") {
		t.Fatalf("line: %q", line)
	}
	if strings.Contains(line, "arn:aws") || strings.Contains(line, "123456789012") {
		t.Fatalf("identifiers on screen: %q", line)
	}
}

func TestErrorLineKeepsContextAroundATypedError(t *testing.T) {
	partial := &awsClient.PartialUserCreationError{Username: "alice", Step: "access key creation", Err: errors.New("key response was empty")}
	line := errorLine(&annotatedError{prefix: "Cancellation requested. Refresh before retrying: ", err: partial})
	if !strings.HasPrefix(line, "Cancellation requested.") || !strings.Contains(line, `user "alice" was created`) {
		t.Fatalf("line: %q", line)
	}
}

func TestPopupAndLineShareThePartialOutcome(t *testing.T) {
	err := &awsClient.PartialUserDeletionError{Username: "alice", Step: "deleting the user", Completed: []string{`removed policy "p"`}, Err: errtextDenied("DeleteUser")}
	p := popupFor(err, true)
	if p == nil || p.title != "Deletion stopped partway" {
		t.Fatalf("popup: %+v", p)
	}
	if line := errorLine(err); line != strings.Join(p.lines, " ") {
		t.Fatalf("line and popup differ:\n%q\n%q", line, strings.Join(p.lines, " "))
	}
}

// errorLines is the one rendering of a failure in a body: a notice for a
// denial, else a wrapped "Error:" line with the details key only when
// there are details, then what it means.
func TestErrorLinesIsTheOneFailureRendering(t *testing.T) {
	plain := func(lines []string) string { return ansi.Strip(strings.Join(lines, "\n")) }
	if got := errorLines(nil, "means", 40, "!"); got != nil {
		t.Fatalf("nil error rendered: %q", got)
	}
	denied := plain(errorLines(awstest.Denied("S3", "PutObject", "s3:PutObject"), "Nothing was uploaded.", 80, "!"))
	for _, want := range []string{noticeTitle, "lack s3:PutObject", "Nothing was uploaded.", "! details"} {
		if !strings.Contains(denied, want) {
			t.Fatalf("denial missing %q:\n%s", want, denied)
		}
	}
	other := errorLines(errors.New("dial tcp: lookup s3.example.com: no such host and a long tail to wrap"), "Use r to retry.", 30, "ctrl+o")
	if text := plain(other); !strings.HasPrefix(text, "Error: ") || !strings.Contains(text, "ctrl+o details") || !strings.HasSuffix(text, "Use r to retry.") {
		t.Fatalf("error lines:\n%s", text)
	}
	for _, line := range other {
		if w := ansi.StringWidth(line); w > 30 {
			t.Fatalf("line %q is %d columns, want at most 30", ansi.Strip(line), w)
		}
	}
	if text := plain(errorLines(plainError("Enter a username."), "", 40, "!")); text != "Error: Enter a username." {
		t.Fatalf("plain error: %q", text)
	}
	if line := ansi.Strip(errorStatus(plainError("Enter a username."), "!", 40)); line != "Error: Enter a username." {
		t.Fatalf("plain status: %q", line)
	}
}

// errorLine on a join keeps every part: the delete failure and the cleanup
// failure annotated after it. Review: 4785342039.
func TestErrorLineKeepsEveryJoinedError(t *testing.T) {
	err := errors.Join(errors.New("delete failed: AccessDenied"), &annotatedError{prefix: "public-access cleanup also failed: ", err: errors.New("put policy denied")})
	if got, want := errorLine(err), "delete failed: AccessDenied; public-access cleanup also failed: put policy denied"; got != want {
		t.Fatalf("errorLine = %q, want %q", got, want)
	}
}
