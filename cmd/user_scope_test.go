package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestUserCreateRejectsBucketPatterns(t *testing.T) {
	for _, buckets := range []string{"*", "prod-*", "logs,*", "a,,b", "ok-bucket,arn:aws:s3:::x", "Bad_Name"} {
		code, _, stderr := runCmd(t, cliRun{}, "user", "create", "bob", "--buckets", buckets)
		if code != 1 || !strings.Contains(stderr, "not a valid bucket name") {
			t.Fatalf("--buckets %q: exit %d\n%s", buckets, code, stderr)
		}
	}
}

func TestParseBucketListTrims(t *testing.T) {
	got, err := parseBucketList(" alpha , beta.example ")
	if err != nil || !reflect.DeepEqual(got, []string{"alpha", "beta.example"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestCLISaveCredentialsIsExclusiveAndPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	if err := saveCredentials(&out, "alice", "AKIA1", "secret"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "alice-AKIA1-credentials.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("new file must be 0600: %v %v", info, err)
	}
	if err := saveCredentials(&out, "alice", "AKIA1", "other"); err == nil {
		t.Fatal("existing credentials were overwritten")
	}

	existing := filepath.Join(home, "bob-AKIA2-credentials.json")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveCredentials(&out, "bob", "AKIA2", "secret"); err == nil {
		t.Fatal("an existing 0644 file was overwritten")
	}
	if raw, _ := os.ReadFile(existing); string(raw) != "keep" {
		t.Fatalf("existing file changed: %q", raw)
	}

	target := filepath.Join(home, "elsewhere")
	if err := os.Symlink(target, filepath.Join(home, "carol-AKIA3-credentials.json")); err == nil {
		if err := saveCredentials(&out, "carol", "AKIA3", "secret"); err == nil {
			t.Fatal("wrote through a symlink")
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatal("symlink target was created")
		}
	}
}

func TestCLISaveCredentialsRefusesWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	var out bytes.Buffer
	if err := saveCredentials(&out, "alice", "AKIA1", "secret"); err == nil || !strings.Contains(err.Error(), "home directory") {
		t.Fatalf("expected a home directory error, got %v", err)
	}
}

func TestCreateBucketHintHasNoAccountID(t *testing.T) {
	for _, code := range []string{"BucketAlreadyExists", "BucketAlreadyOwnedByYou"} {
		_, _, stderr := runCmd(t, cliRun{s3: &cliS3{createErr: awstest.APIErr("S3", "CreateBucket", code, "taken")}}, "bucket", "create", "photos")
		if regexp.MustCompile(`\d{12}`).MatchString(stderr) {
			t.Fatalf("%s: account ID in output:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "photos-<suffix>") {
			t.Fatalf("%s: generic hint missing:\n%s", code, stderr)
		}
	}
}

// http-copy writes to a bucket that already exists, so it must accept names
// that today's creation rules reject, and only refuse what cannot be a
// bucket at all.
func TestHTTPCopyDestinationAcceptsExistingBucketNames(t *testing.T) {
	for _, name := range []string{"Legacy_Bucket", "xn--example-bucket", "example-bucket"} {
		bucket, key, err := parseS3Dest("s3://" + name + "/key")
		if err != nil || bucket != name || key != "key" {
			t.Errorf("%s: %q %q %v", name, bucket, key, err)
		}
	}
	for _, name := range []string{"bad*name", "bad?name", "bad name", "bad\tname", "bad\x1bname"} {
		if _, _, err := parseS3Dest("s3://" + name + "/key"); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestCLIBucketNamesAreValidatedBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{
		{"bucket", "create", "Bad_Name"},
		{"bucket", "create", "xn--reserved"},
	} {
		code, _, stderr := runCmd(t, cliRun{}, args...)
		if code == 0 || (!strings.Contains(stderr, "lowercase") && !strings.Contains(stderr, "reserved")) {
			t.Fatalf("%v: exit %d\n%s", args, code, stderr)
		}
	}
}
