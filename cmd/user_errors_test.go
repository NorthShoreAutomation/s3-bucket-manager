package cmd

import (
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

func TestNotManagedUserMessageKeepsContext(t *testing.T) {
	plain := cliMessage(&awsClient.NotManagedUserError{Username: "bob"})
	if !strings.Contains(plain, `"bob"`) || !strings.Contains(plain, "not managed by s3m") {
		t.Fatalf("message: %q", plain)
	}
	denied := cliMessage(&awsClient.NotManagedUserError{Username: "bob", Err: awstest.APIErr("IAM", "ListUserTags", "AccessDenied", "denied")})
	if !strings.Contains(denied, "could not confirm") && !strings.Contains(denied, "Could not confirm") {
		t.Fatalf("denied tag read lost its context: %q", denied)
	}
	if strings.Contains(denied, "press r") {
		t.Fatalf("TUI wording in CLI message: %q", denied)
	}
}
