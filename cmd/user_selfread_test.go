package cmd

import (
	"context"
	"fmt"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// createIAM accepts every step of user creation.
type createIAM struct{ awsClient.IAMAPI }

func (createIAM) CreateUser(context.Context, *iam.CreateUserInput, ...func(*iam.Options)) (*iam.CreateUserOutput, error) {
	return &iam.CreateUserOutput{}, nil
}

func (createIAM) TagUser(context.Context, *iam.TagUserInput, ...func(*iam.Options)) (*iam.TagUserOutput, error) {
	return &iam.TagUserOutput{}, nil
}

func (createIAM) PutUserPolicy(context.Context, *iam.PutUserPolicyInput, ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	return &iam.PutUserPolicyOutput{}, nil
}

func (createIAM) CreateAccessKey(context.Context, *iam.CreateAccessKeyInput, ...func(*iam.Options)) (*iam.CreateAccessKeyOutput, error) {
	return &iam.CreateAccessKeyOutput{AccessKey: &iamtypes.AccessKey{AccessKeyId: sdkaws.String("AKIAEXAMPLE"), SecretAccessKey: sdkaws.String("secret")}}, nil
}

func TestCLIUserCreateNotesOmittedSelfRead(t *testing.T) {
	var buckets []string
	for i := range 7 {
		buckets = append(buckets, fmt.Sprintf("example-bucket-%05d", i))
	}
	client := &awsClient.Client{IAM: createIAM{}, Region: "us-east-1"}
	code, _, stderr := runCmd(t, cliRun{client: client, stdin: "n\n"}, "user", "create", "demo-uploader", "--buckets", strings.Join(buckets, ","))
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "self-read grant was left out") {
		t.Fatalf("the CLI must say self-read was left out:\n%s", stderr)
	}

	code, _, stderr = runCmd(t, cliRun{client: client, stdin: "n\n"}, "user", "create", "demo-uploader", "--buckets", "example-bucket")
	if code != 0 || strings.Contains(stderr, "self-read") {
		t.Fatalf("a small policy must not get the note (exit %d):\n%s", code, stderr)
	}
}
