package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// runWithInput runs args with stdin set to input.
func runWithInput(t *testing.T, client *awsClient.Client, input string, args ...string) (int, string) {
	t.Helper()
	resetCLIGlobals()
	accessPrefix, accessPublic, accessPrivate, accessYes = "", false, false, false
	deleteUserYes = false
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) { return client, nil }
	t.Cleanup(func() {
		newClient = prev
		resetCLIGlobals()
		accessPrefix, accessPublic, accessPrivate, accessYes = "", false, false, false
		deleteUserYes = false
	})
	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(bucketCmd, accessCmd, userCmd)
	root.SetIn(strings.NewReader(input))
	var out, errOut bytes.Buffer
	code := execute(root, args, &out, &errOut)
	return code, out.String() + errOut.String()
}

func TestBucketDeleteAsksForTheBucketName(t *testing.T) {
	for _, typed := range []string{"y\n", "Y\n", "yes\n", "B\n", "\n"} {
		fake := &cliS3{location: "us-east-1"}
		code, out := runWithInput(t, &awsClient.Client{S3: fake, Region: "us-east-1"}, typed, "bucket", "delete", "b")
		if code != 0 || fake.deleteRegion != "" || !strings.Contains(out, "Cancelled.") {
			t.Fatalf("%q deleted the bucket (exit %d):\n%s", typed, code, out)
		}
		if !strings.Contains(out, "Type b to confirm:") {
			t.Fatalf("prompt:\n%s", out)
		}
	}
	fake := &cliS3{location: "us-east-1"}
	if code, out := runWithInput(t, &awsClient.Client{S3: fake, Region: "us-east-1"}, "b\n", "bucket", "delete", "b"); code != 0 || fake.deleteRegion == "" {
		t.Fatalf("the exact name did not delete (exit %d):\n%s", code, out)
	}
}

func TestUserDeleteAsksForTheUserName(t *testing.T) {
	// The client has no IAM: any attempt to delete would fail the test.
	code, out := runWithInput(t, &awsClient.Client{Region: "us-east-1"}, "y\n", "user", "delete", "alice")
	if code != 0 || !strings.Contains(out, "Type alice to confirm:") || !strings.Contains(out, "Cancelled.") {
		t.Fatalf("y must not delete a user (exit %d):\n%s", code, out)
	}
}

func TestAccessPublicAsksForYes(t *testing.T) {
	fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}}
	code, out := runWithInput(t, &awsClient.Client{S3: fake, Region: "us-east-1"}, "y\n", "access", "set", "b", "--public")
	if code != 0 || fake.writes != 0 || !strings.Contains(out, "Type yes to confirm:") {
		t.Fatalf("y made the bucket public (exit %d, %d writes):\n%s", code, fake.writes, out)
	}
	fake = &accessS3{cliS3: &cliS3{location: "us-east-1"}}
	if code, out := runWithInput(t, &awsClient.Client{S3: fake, Region: "us-east-1"}, "YES\n", "access", "set", "b", "--public"); code != 0 || fake.writes == 0 {
		t.Fatalf("YES did not confirm (exit %d):\n%s", code, out)
	}
}
