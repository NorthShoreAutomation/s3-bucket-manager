package cmd

import (
	"context"
	"fmt"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// loosenS3 fails the policy write after loosening Block Public Access, and
// then fails to put the settings back.
type loosenS3 struct{ *accessS3 }

func (f *loosenS3) PutBucketPolicy(context.Context, *s3.PutBucketPolicyInput, ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error) {
	return nil, apiFailure("PutBucketPolicy", "AccessDenied", "Access Denied")
}

func (f *loosenS3) DeletePublicAccessBlock(context.Context, *s3.DeletePublicAccessBlockInput, ...func(*s3.Options)) (*s3.DeletePublicAccessBlockOutput, error) {
	return nil, apiFailure("DeletePublicAccessBlock", "AccessDenied", "Access Denied")
}

func TestCLIAccessPublicReportsLoosenedSettings(t *testing.T) {
	fake := &loosenS3{&accessS3{cliS3: &cliS3{location: "us-east-1"}}}
	code, _, stderr := runCmd(t, cliRun{s3: fake}, "access", "set", "example-bucket", "--prefix", "docs/", "--public", "--yes")
	if code == 0 {
		t.Fatal("a failed grant must fail")
	}
	if !strings.Contains(stderr, "remain loosened") {
		t.Fatalf("the CLI dropped the warning that Block Public Access was left loosened:\n%s", stderr)
	}
	if strings.Contains(stderr, "operation error") || strings.Contains(stderr, "RequestID") {
		t.Fatalf("raw SDK text shown:\n%s", stderr)
	}
}

// deleteIAM is a managed user whose policy list is denied.
type deleteIAM struct{ awsClient.IAMAPI }

func (deleteIAM) ListUserTags(context.Context, *iam.ListUserTagsInput, ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	return &iam.ListUserTagsOutput{Tags: []iamtypes.Tag{{Key: sdkaws.String("s3m:managed"), Value: sdkaws.String("true")}}}, nil
}

func (deleteIAM) ListUserPolicies(context.Context, *iam.ListUserPoliciesInput, ...func(*iam.Options)) (*iam.ListUserPoliciesOutput, error) {
	return nil, &smithy.OperationError{ServiceID: "IAM", OperationName: "ListUserPolicies",
		Err: &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}}
}

func TestCLIUserDeleteSaysTheUserStillExists(t *testing.T) {
	code, out := runWithInput(t, &awsClient.Client{IAM: deleteIAM{}, Region: "us-east-1"}, "", "user", "delete", "alice", "--yes")
	if code == 0 {
		t.Fatal("a stopped deletion must fail")
	}
	if !strings.Contains(out, "still exists") || !strings.Contains(out, "iam:ListUserPolicies") {
		t.Fatalf("the CLI dropped the partial-deletion context:\n%s", out)
	}
}

func TestCLIMessageKeepsRefreshProgress(t *testing.T) {
	denied := &smithy.OperationError{ServiceID: "IAM", OperationName: "PutUserPolicy",
		Err: &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}}
	cause := fmt.Errorf("could not set policy for user %q: %w", "bob", denied)
	got := cliMessage(fmt.Errorf("refresh skipped %s (%s) and updated %d: %w", "1 user", `"bob"`, 2, cause))
	if !strings.Contains(got, `refresh skipped 1 user ("bob") and updated 2`) || !strings.Contains(got, "iam:PutUserPolicy") {
		t.Fatalf("refresh progress lost: %q", got)
	}
	if strings.Contains(got, "operation error") {
		t.Fatalf("raw SDK text: %q", got)
	}
}

// restoreS3 removes the public grant but cannot turn Block Public Access
// back on.
type restoreS3 struct{ *accessS3 }

func (f *restoreS3) PutPublicAccessBlock(context.Context, *s3.PutPublicAccessBlockInput, ...func(*s3.Options)) (*s3.PutPublicAccessBlockOutput, error) {
	return nil, apiFailure("PutPublicAccessBlock", "AccessDenied", "Access Denied")
}

func TestCLIAccessPrivateReportsUnrestoredBlock(t *testing.T) {
	fake := &restoreS3{&accessS3{cliS3: &cliS3{location: "us-east-1"},
		policy: `{"Version":"2012-10-17","Statement":[{"Sid":"s3m-public-docs","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::example-bucket/docs/*"}]}`}}
	code, _, stderr := runCmd(t, cliRun{s3: fake}, "access", "set", "example-bucket", "--prefix", "docs/", "--private", "--yes")
	if code == 0 {
		t.Fatal("an unrestored block must fail")
	}
	if !strings.Contains(stderr, "grants were removed, but public access blocks could not be restored") ||
		!strings.Contains(stderr, "s3:PutBucketPublicAccessBlock") {
		t.Fatalf("the CLI dropped the restore failure:\n%s", stderr)
	}
}

func TestCLIUserDeleteListsCompletedSteps(t *testing.T) {
	err := &awsClient.PartialUserDeletionError{Username: "alice", Step: "deleting access keys",
		Completed: []string{"removed policy s3m-bucket-access"},
		Err: &smithy.OperationError{ServiceID: "IAM", OperationName: "DeleteAccessKey",
			Err: &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}}}
	got := cliMessage(fmt.Errorf("could not delete user %q: %w", "alice", err))
	for _, want := range []string{"removed policy s3m-bucket-access", `The user "alice" still exists`, "iam:DeleteAccessKey"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestCLIErrorIsNotCutToStatusBarWidth(t *testing.T) {
	long := "The bucket you tried to delete is not empty. You must delete all versions in the bucket before you delete the bucket itself."
	got := cliMessage(apiFailure("DeleteBucket", "BucketNotEmpty", long))
	if !strings.Contains(got, "before you delete the bucket itself.") || strings.HasSuffix(got, "...") {
		t.Fatalf("CLI error was truncated: %q", got)
	}
}
