package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestAccessShowReportsUnknownWhenPolicyUnreadable(t *testing.T) {
	unreadable := fmt.Errorf("could not read bucket policy for %q: %w: %w", "b", awsClient.ErrPolicyUnreadable, errors.New("api error AccessDenied: Access Denied"))
	accesses := []model.PrefixAccess{{Prefix: "docs/"}, {Prefix: "images/"}}
	var out, warnings bytes.Buffer
	if err := writePrefixAccess(&out, &warnings, accesses, unreadable, false); err != nil {
		t.Fatalf("unreadable policy must not fail show: %v", err)
	}
	for _, want := range []string{"docs/", "images/", "unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "PUBLIC") {
		t.Fatalf("claimed a known state:\n%s", out.String())
	}
	if got := strings.Count(warnings.String(), "\n"); got != 1 || !strings.Contains(warnings.String(), "not readable with these credentials") {
		t.Fatalf("expected one note line, got %q", warnings.String())
	}

	out.Reset()
	warnings.Reset()
	if err := writePrefixAccess(&out, &warnings, accesses, unreadable, true); err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2 || decoded[0]["Known"] != false || decoded[0]["Prefix"] != "docs/" {
		t.Fatalf("json: %v", decoded)
	}
}

func TestAccessShowKnownAndFailingPolicy(t *testing.T) {
	var out, warnings bytes.Buffer
	known := []model.PrefixAccess{{Prefix: "pub/", IsPublic: true, Known: true}, {Prefix: "priv/", Known: true}}
	if err := writePrefixAccess(&out, &warnings, known, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "PUBLIC") || !strings.Contains(out.String(), "private") || warnings.Len() != 0 {
		t.Fatalf("known output: %s / %s", out.String(), warnings.String())
	}
	if err := writePrefixAccess(&out, &warnings, nil, errors.New("throttled"), false); err == nil {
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
	denied := apiFailure("ListUserTags", "AccessDenied", "User: arn:aws:iam::123456789012:user/alice is not authorized")
	if err := writeUserList(&out, &warnings, []model.User{{Name: "alice"}}, denied, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(warnings.String(), "arn:aws") || strings.Contains(warnings.String(), "123456789012") || strings.Contains(warnings.String(), "operation error") {
		t.Fatalf("raw error in warning: %s", warnings.String())
	}
}

func TestAccessShowMarksCustomisedGrants(t *testing.T) {
	var out, warnings bytes.Buffer
	accesses := []model.PrefixAccess{{Prefix: "docs/", Known: true, IsPublic: true, Customised: true}, {Prefix: "media/", Known: true, IsPublic: true}}
	if err := writePrefixAccess(&out, &warnings, accesses, nil, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.Contains(lines[1], "PUBLIC (customised)") || strings.Contains(lines[2], "customised") || !strings.Contains(lines[2], "PUBLIC") {
		t.Fatalf("output:\n%s", out.String())
	}
}
