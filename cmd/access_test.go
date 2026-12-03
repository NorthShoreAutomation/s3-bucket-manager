package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

func TestAccessShowReportsUnknownWhenPolicyUnreadable(t *testing.T) {
	unreadable := fmt.Errorf("could not read bucket policy for %q: %w: %w", "b", awsClient.ErrPolicyUnreadable, errors.New("api error AccessDenied: Access Denied"))
	accesses := []model.PrefixAccess{{Prefix: "docs/"}, {Prefix: "images/"}}
	var out bytes.Buffer
	err := writePrefixAccess(&out, accesses, unreadable, false)
	// The table is printed, then the command fails, so a script that only
	// checks the exit status or greps for PUBLIC does not read unknown as
	// private.
	if err == nil || !strings.Contains(err.Error(), "unknown for 2 prefixes") || !strings.Contains(err.Error(), "s3:GetBucketPolicy") {
		t.Fatalf("unknown prefixes must fail after printing: %v", err)
	}
	for _, want := range []string{"docs/", "images/", "unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "PUBLIC") {
		t.Fatalf("claimed a known state:\n%s", out.String())
	}

	out.Reset()
	if err := writePrefixAccess(&out, accesses, unreadable, true); err == nil {
		t.Fatal("unknown prefixes must fail with --json too")
	}
	var decoded []map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2 || decoded[0]["Known"] != false || decoded[0]["Prefix"] != "docs/" {
		t.Fatalf("json: %v", decoded)
	}
	if v, ok := decoded[0]["IsPublic"]; !ok || v != nil {
		t.Fatalf("unknown IsPublic must be an explicit null, got %v (present %v)", v, ok)
	}
}

func TestAccessShowJSONKeepsKnownValues(t *testing.T) {
	var out bytes.Buffer
	known := []model.PrefixAccess{{Prefix: "pub/", IsPublic: true, Known: true}, {Prefix: "priv/", Known: true}}
	if err := writePrefixAccess(&out, known, nil, true); err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded[0]["IsPublic"] != true || decoded[1]["IsPublic"] != false || decoded[1]["Known"] != true {
		t.Fatalf("json: %v", decoded)
	}
}

func TestCLIAccessShowExitsNonZeroWhenUnknown(t *testing.T) {
	fake := &unreadablePolicyS3{&accessS3{cliS3: &cliS3{location: "us-east-1"}}}
	code, stdout, stderr := runCmd(t, cliRun{s3: fake}, "access", "show", "example-bucket", "--json")
	if code == 0 || !strings.Contains(stdout, `"IsPublic": null`) {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

func TestAccessShowKnownAndFailingPolicy(t *testing.T) {
	var out, warnings bytes.Buffer
	known := []model.PrefixAccess{{Prefix: "pub/", IsPublic: true, Known: true}, {Prefix: "priv/", Known: true}}
	if err := writePrefixAccess(&out, known, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "PUBLIC") || !strings.Contains(out.String(), "private") {
		t.Fatalf("known output: %s / %s", out.String(), warnings.String())
	}
	if err := writePrefixAccess(&out, nil, errors.New("throttled"), false); err == nil {
		t.Fatal("other policy failures must still fail")
	}
}

func TestCommandOutputGoesToTheCommandWriter(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"bucket", "create", "example-bucket"}, `Created bucket "example-bucket"`},
		{[]string{"bucket", "delete", "example-bucket", "--yes"}, `Deleted bucket "example-bucket"`},
		{[]string{"access", "show", "example-bucket"}, "has no prefixes"},
	} {
		code, stdout, stderr := runCmd(t, cliRun{s3: &accessS3{cliS3: &cliS3{location: "us-east-1"}}}, tc.args...)
		if code != 0 || !strings.Contains(stdout, tc.want) {
			t.Fatalf("%v: exit %d\nstdout: %q\nstderr: %s", tc.args, code, stdout, stderr)
		}
	}
}

func TestAskYesNoReadsTheCommandInput(t *testing.T) {
	for input, want := range map[string]bool{"y\n": true, "Y\n": true, " y \n": true, "yes\n": false, "\n": false, "": false} {
		var out bytes.Buffer
		if got := askYesNo(strings.NewReader(input), &out, "Save? "); got != want || out.String() != "Save? " {
			t.Errorf("%q: got %v (%q), want %v", input, got, out.String(), want)
		}
	}
}

func TestUserListWarningIsPlain(t *testing.T) {
	var out, warnings bytes.Buffer
	denied := awstest.APIErr("IAM", "ListUserTags", "AccessDenied", "User: arn:aws:iam::123456789012:user/alice is not authorized")
	if err := writeUserList(&out, &warnings, []model.User{{Name: "alice"}}, denied, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(warnings.String(), "arn:aws") || strings.Contains(warnings.String(), "123456789012") || strings.Contains(warnings.String(), "operation error") {
		t.Fatalf("raw error in warning: %s", warnings.String())
	}
}

func TestAccessShowMarksCustomisedGrants(t *testing.T) {
	var out bytes.Buffer
	accesses := []model.PrefixAccess{{Prefix: "docs/", Known: true, IsPublic: true, Customised: true}, {Prefix: "media/", Known: true, IsPublic: true}}
	if err := writePrefixAccess(&out, accesses, nil, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.Contains(lines[1], "PUBLIC (customised)") || strings.Contains(lines[2], "customised") || !strings.Contains(lines[2], "PUBLIC") {
		t.Fatalf("output:\n%s", out.String())
	}
}

// unreadablePolicyS3 lists one folder and denies the bucket policy read.
type unreadablePolicyS3 struct{ *accessS3 }

func (f *unreadablePolicyS3) ListObjectsV2(context.Context, *s3.ListObjectsV2Input, ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	return &s3.ListObjectsV2Output{CommonPrefixes: []s3types.CommonPrefix{{Prefix: sdkaws.String("docs/")}}}, nil
}

func (f *unreadablePolicyS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	return nil, awstest.APIErr("S3", "GetBucketPolicy", "AccessDenied", "Access Denied")
}

func TestCLIAccessShowJSONWithNoPrefixesIsAnEmptyList(t *testing.T) {
	fake := &accessS3{cliS3: &cliS3{location: "us-east-1"}}
	code, stdout, stderr := runCmd(t, cliRun{s3: fake}, "access", "show", "example-bucket", "--json")
	var entries []prefixAccessJSON
	if code != 0 || json.Unmarshal([]byte(stdout), &entries) != nil || entries == nil || len(entries) != 0 {
		t.Fatalf("want exit 0 and [], got exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}
