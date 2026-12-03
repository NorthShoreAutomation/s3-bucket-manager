package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// accessS3 adds a bucket policy and public access block to cliS3.
type accessS3 struct {
	*cliS3
	policy string
	writes int
}

func (f *accessS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	if f.policy == "" {
		return nil, &smithy.GenericAPIError{Code: "NoSuchBucketPolicy"}
	}
	return &s3.GetBucketPolicyOutput{Policy: sdkaws.String(f.policy)}, nil
}
func (f *accessS3) GetPublicAccessBlock(context.Context, *s3.GetPublicAccessBlockInput, ...func(*s3.Options)) (*s3.GetPublicAccessBlockOutput, error) {
	return nil, &smithy.GenericAPIError{Code: "NoSuchPublicAccessBlockConfiguration"}
}
func (f *accessS3) PutPublicAccessBlock(context.Context, *s3.PutPublicAccessBlockInput, ...func(*s3.Options)) (*s3.PutPublicAccessBlockOutput, error) {
	f.writes++
	return &s3.PutPublicAccessBlockOutput{}, nil
}
func (f *accessS3) PutBucketPolicy(_ context.Context, p *s3.PutBucketPolicyInput, _ ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error) {
	f.writes++
	f.policy = sdkaws.ToString(p.Policy)
	return &s3.PutBucketPolicyOutput{}, nil
}
func (f *accessS3) DeleteBucketPolicy(context.Context, *s3.DeleteBucketPolicyInput, ...func(*s3.Options)) (*s3.DeleteBucketPolicyOutput, error) {
	f.writes++
	f.policy = ""
	return &s3.DeleteBucketPolicyOutput{}, nil
}

func runAccessCLI(t *testing.T, fake awsClient.S3API, args ...string) (int, string, string) {
	t.Helper()
	resetCLIGlobals()
	accessPrefix, accessPublic, accessPrivate, accessYes = "", false, false, false
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		return &awsClient.Client{S3: fake, Region: "us-east-1"}, nil
	}
	t.Cleanup(func() {
		newClient = prev
		resetCLIGlobals()
		accessPrefix, accessPublic, accessPrivate, accessYes = "", false, false, false
	})
	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(accessCmd)
	var out, errOut bytes.Buffer
	code := execute(root, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAccessPrivateNoMatchSaysNothingChanged(t *testing.T) {
	fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}}
	code, out, stderr := runAccessCLI(t, fake, "access", "set", "bucket", "--prefix", "docs/", "--private")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(out, "No s3m public grant existed for bucket/docs/; nothing changed") || strings.Contains(out, "PRIVATE") {
		t.Fatalf("output must not claim a change:\n%s", out)
	}
	if fake.writes != 0 {
		t.Fatalf("no-op made %d writes", fake.writes)
	}
}

func TestAccessPrivateReportsRemovedGrant(t *testing.T) {
	fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}, policy: `{"Version":"2012-10-17","Statement":[{"Sid":"s3m-public-docs","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/docs/*"}]}`}
	code, out, stderr := runAccessCLI(t, fake, "access", "set", "bucket", "--prefix", "docs", "--private")
	if code != 0 || !strings.Contains(out, "Removed public grant for bucket/docs/") {
		t.Fatalf("exit %d\nout: %s\nerr: %s", code, out, stderr)
	}
	if !strings.Contains(stderr, `"docs/"`) {
		t.Fatalf("normalised prefix must be noted:\n%s", stderr)
	}
}

func TestAccessPublicRejectsWideningPrefix(t *testing.T) {
	for _, prefix := range []string{"*", "docs*", "a?/", "${aws:username}/"} {
		fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}}
		code, _, stderr := runAccessCLI(t, fake, "access", "set", "bucket", "--prefix", prefix, "--public", "--yes")
		if code == 0 || fake.writes != 0 || !strings.Contains(stderr, "not allowed") {
			t.Fatalf("%q: exit %d writes %d\n%s", prefix, code, fake.writes, stderr)
		}
	}
}

func TestAccessPublicNormalisesPrefix(t *testing.T) {
	fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}}
	code, out, stderr := runAccessCLI(t, fake, "access", "set", "bucket", "--prefix", "docs", "--public", "--yes")
	if code != 0 || !strings.Contains(fake.policy, `arn:aws:s3:::bucket/docs/*`) {
		t.Fatalf("exit %d policy %s\n%s%s", code, fake.policy, out, stderr)
	}
	if !strings.Contains(stderr, `Note: using prefix "docs/"`) {
		t.Fatalf("normalisation note missing:\n%s", stderr)
	}
}
