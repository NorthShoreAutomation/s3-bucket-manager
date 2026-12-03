package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/smithy-go"

	awsClient "github.com/dcorbell/s3m/internal/aws"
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
