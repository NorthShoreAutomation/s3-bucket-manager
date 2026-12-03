package errtext

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/processcreds"
	"github.com/aws/smithy-go"

	"github.com/dcorbell/s3m/internal/aws"
)

// TestCredentialProcessFailureIsPlain: a credential_process that needed
// input while the TUI ran reads as one plain line naming the profile and
// what to do, whatever wraps it. Issue #112.
func TestCredentialProcessFailureIsPlain(t *testing.T) {
	cause := &aws.CredentialProcessError{Profile: "work\x1b[2J", Err: &processcreds.ProviderError{Err: errors.New("error in credential_process: exit status 1")}}
	op := &smithy.OperationError{ServiceID: "S3", OperationName: "ListBuckets",
		Err: fmt.Errorf("get identity: get credentials: failed to refresh cached credentials, %w", cause)}
	for _, err := range []error{cause, op, fmt.Errorf("unable to get AWS account info: %w", op)} {
		line := Line(err, "press r")
		for _, want := range []string{`Profile "work\x1b[2J"`, "its credential_process failed while s3m was running and can't prompt here", "Refresh the credentials outside s3m (for example, aws sso login) and press r."} {
			if !strings.Contains(line, want) {
				t.Fatalf("line %q lacks %q", line, want)
			}
		}
		for _, banned := range []string{"exit status", "process provider error", "\x1b"} {
			if strings.Contains(line, banned) {
				t.Fatalf("line %q has %q", line, banned)
			}
		}
	}
}
