package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

func runUserCLI(t *testing.T, args ...string) (int, string) {
	t.Helper()
	resetCLIGlobals()
	userBuckets, userPermission = "", "read-write-delete"
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		t.Fatal("invalid input must be rejected before connecting to AWS")
		return nil, nil
	}
	t.Cleanup(func() { newClient = prev; resetCLIGlobals(); userBuckets = "" })
	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(userCmd)
	var out, errOut bytes.Buffer
	code := execute(root, args, &out, &errOut)
	return code, errOut.String()
}

func TestUserCreateRejectsBucketPatterns(t *testing.T) {
	for _, buckets := range []string{"*", "prod-*", "logs,*", "a,,b", "ok-bucket,arn:aws:s3:::x", "Bad_Name"} {
		code, stderr := runUserCLI(t, "user", "create", "bob", "--buckets", buckets)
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
		_, _, stderr := runCLI(t, &cliS3{createErr: apiFailure("CreateBucket", code, "taken")}, "bucket", "create", "photos")
		if regexp.MustCompile(`\d{12}`).MatchString(stderr) {
			t.Fatalf("%s: account ID in output:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "photos-<suffix>") {
			t.Fatalf("%s: generic hint missing:\n%s", code, stderr)
		}
	}
}
