package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// cliS3 is a fake S3 service for driving commands end to end.
type cliS3 struct {
	awsClient.S3API

	listErr   error
	createErr error

	location      string
	headObjectTag string
	headObjectErr error
	putErr        error

	put          *s3.PutObjectInput
	putBody      string
	putRegion    string
	listRegion   string
	deleteRegion string
	headCalls    int
}

func apiFailure(op, code, message string) error {
	return &smithy.OperationError{ServiceID: "S3", OperationName: op,
		Err: &smithy.GenericAPIError{Code: code, Message: message}}
}

func optRegion(optFns []func(*s3.Options)) string {
	var o s3.Options
	for _, fn := range optFns {
		fn(&o)
	}
	return o.Region
}

func (f *cliS3) ListBuckets(context.Context, *s3.ListBucketsInput, ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return &s3.ListBucketsOutput{}, nil
}

func (f *cliS3) CreateBucket(context.Context, *s3.CreateBucketInput, ...func(*s3.Options)) (*s3.CreateBucketOutput, error) {
	return nil, f.createErr
}

func (f *cliS3) HeadBucket(context.Context, *s3.HeadBucketInput, ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	return nil, errors.New("no region header")
}

func (f *cliS3) GetBucketLocation(context.Context, *s3.GetBucketLocationInput, ...func(*s3.Options)) (*s3.GetBucketLocationOutput, error) {
	if f.location == "" {
		return nil, apiFailure("GetBucketLocation", "AccessDenied", "Access Denied")
	}
	return &s3.GetBucketLocationOutput{LocationConstraint: s3types.BucketLocationConstraint(f.location)}, nil
}

func (f *cliS3) ListObjectsV2(_ context.Context, _ *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.listRegion = optRegion(optFns)
	return &s3.ListObjectsV2Output{KeyCount: sdkaws.Int32(0)}, nil
}

func (f *cliS3) DeleteBucket(_ context.Context, _ *s3.DeleteBucketInput, optFns ...func(*s3.Options)) (*s3.DeleteBucketOutput, error) {
	f.deleteRegion = optRegion(optFns)
	return &s3.DeleteBucketOutput{}, nil
}

func (f *cliS3) HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.headCalls++
	if f.headObjectErr != nil {
		return nil, f.headObjectErr
	}
	return &s3.HeadObjectOutput{ETag: sdkaws.String(f.headObjectTag)}, nil
}

func (f *cliS3) PutObject(_ context.Context, in *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.put = in
	f.putRegion = optRegion(optFns)
	body, _ := io.ReadAll(in.Body)
	f.putBody = string(body)
	if f.putErr != nil {
		return nil, f.putErr
	}
	return &s3.PutObjectOutput{}, nil
}

func resetCLIGlobals() {
	profile, region, bucket = "", "", ""
	jsonOut, debug = false, false
	deleteBucketYes = false
	httpCopyOverwrite = false
	httpCopyAllowPrivate = false
	httpCopyPartSize = "0"
	httpCopyConcurrency = 0
}

// runCLI executes args against a fresh root wired like the real one, with
// AWS replaced by fake. It returns the exit code and captured output.
func runCLI(t *testing.T, fake *cliS3, args ...string) (int, string, string) {
	t.Helper()
	resetCLIGlobals()
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		return &awsClient.Client{S3: fake, Region: "us-east-1", Account: "123456789012"}, nil
	}
	t.Cleanup(func() { newClient = prev; resetCLIGlobals() })

	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(bucketCmd, accessCmd, httpCopyCmd)
	var out, errOut bytes.Buffer
	code := execute(root, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func nonEmptyLines(s string) []string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestDeniedListBucketsPrintsOneLineAndHint(t *testing.T) {
	fake := &cliS3{listErr: apiFailure("ListBuckets", "AccessDenied",
		"User: arn:aws:iam::123456789012:user/x is not authorized to perform: s3:ListAllMyBuckets")}
	code, _, stderr := runCLI(t, fake, "bucket", "list")
	if code != 1 {
		t.Fatalf("exit code %d", code)
	}
	lines := nonEmptyLines(stderr)
	if len(lines) != 2 {
		t.Fatalf("want one error line and one hint, got:\n%s", stderr)
	}
	if lines[0] != "Error: List buckets not permitted: these credentials lack s3:ListAllMyBuckets." {
		t.Fatalf("error line: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "Hint: ") || !strings.Contains(lines[1], "--bucket <name>") || !strings.Contains(lines[1], "s3m access show <bucket>") {
		t.Fatalf("hint line: %q", lines[1])
	}
	if strings.Contains(stderr, "Usage:") || strings.Contains(stderr, "arn:aws") {
		t.Fatalf("usage or raw text shown:\n%s", stderr)
	}
}

func TestUnknownFlagStillShowsUsage(t *testing.T) {
	code, _, stderr := runCLI(t, &cliS3{}, "bucket", "list", "--nope")
	if code != 1 {
		t.Fatalf("exit code %d", code)
	}
	if !strings.HasPrefix(stderr, "Error: unknown flag: --nope\n") || strings.Count(stderr, "Error:") != 1 {
		t.Fatalf("error line:\n%s", stderr)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Fatalf("usage missing:\n%s", stderr)
	}
}

func TestWrongArgumentCountStillShowsUsage(t *testing.T) {
	code, _, stderr := runCLI(t, &cliS3{}, "bucket", "create")
	if code != 1 || !strings.Contains(stderr, "Usage:") || strings.Count(stderr, "Error:") != 1 {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
}

func TestDebugAddsRawErrorChain(t *testing.T) {
	fake := &cliS3{listErr: apiFailure("ListBuckets", "AccessDenied", "Access Denied")}
	_, _, plain := runCLI(t, fake, "bucket", "list")
	if strings.Contains(plain, "operation error") {
		t.Fatalf("raw chain without --debug:\n%s", plain)
	}
	_, _, stderr := runCLI(t, fake, "bucket", "list", "--debug")
	lines := nonEmptyLines(stderr)
	if !strings.HasPrefix(lines[0], "Error: List buckets not permitted") {
		t.Fatalf("first line: %q", lines[0])
	}
	if !strings.Contains(stderr, "operation error S3: ListBuckets") || !strings.Contains(stderr, "AccessDenied") {
		t.Fatalf("raw chain missing:\n%s", stderr)
	}
}

func TestCredentialFailureAtStartupIsPlainAndCLIWorded(t *testing.T) {
	resetCLIGlobals()
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		return nil, &smithy.OperationError{ServiceID: "STS", OperationName: "GetCallerIdentity",
			Err: &smithy.GenericAPIError{Code: "ExpiredToken", Message: "The security token included in the request is expired"}}
	}
	t.Cleanup(func() { newClient = prev })
	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(bucketCmd)
	var out, errOut bytes.Buffer
	if code := execute(root, []string{"bucket", "list"}, &out, &errOut); code != 1 {
		t.Fatalf("exit code %d", code)
	}
	lines := nonEmptyLines(errOut.String())
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "Error: AWS credentials are invalid or expired.") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}
	if strings.Contains(lines[0], "press r") {
		t.Fatalf("TUI wording in CLI: %q", lines[0])
	}
}

func TestCreateBucketNameHintOnlyForTakenNames(t *testing.T) {
	for _, code := range []string{"BucketAlreadyExists", "BucketAlreadyOwnedByYou"} {
		_, _, stderr := runCLI(t, &cliS3{createErr: apiFailure("CreateBucket", code, "taken")}, "bucket", "create", "photos")
		if !strings.Contains(stderr, "Hint: try another name, such as photos-<suffix>;") {
			t.Fatalf("%s: hint missing:\n%s", code, stderr)
		}
	}
	_, _, stderr := runCLI(t, &cliS3{createErr: apiFailure("CreateBucket", "AccessDenied", "Access Denied")}, "bucket", "create", "photos")
	if strings.Contains(stderr, "Hint:") || strings.Contains(stderr, "taken") {
		t.Fatalf("name hint on a denial:\n%s", stderr)
	}
	if !strings.Contains(stderr, "Error: Create bucket not permitted: these credentials lack s3:CreateBucket.") {
		t.Fatalf("denial message:\n%s", stderr)
	}
}

func TestBucketDeleteResolvesRegion(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCLI(t, fake, "bucket", "delete", "b", "--yes")
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	if fake.listRegion != "eu-west-2" || fake.deleteRegion != "eu-west-2" {
		t.Fatalf("regions: list %q delete %q", fake.listRegion, fake.deleteRegion)
	}
}

func TestBucketDeleteRegionFallbackWarns(t *testing.T) {
	fake := &cliS3{}
	code, _, stderr := runCLI(t, fake, "bucket", "delete", "b", "--yes")
	if code != 0 || fake.deleteRegion != "us-east-1" || !strings.Contains(stderr, "Warning:") {
		t.Fatalf("code %d region %q stderr:\n%s", code, fake.deleteRegion, stderr)
	}
}

func sourceServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/file.txt"
}

func TestHTTPCopySendsIfNoneMatchByDefault(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", sourceServer(t), "s3://b/dir/file.txt")
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	if fake.put == nil || sdkaws.ToString(fake.put.IfNoneMatch) != "*" || fake.put.IfMatch != nil {
		t.Fatalf("conditions: %+v", fake.put)
	}
	if fake.putRegion != "eu-west-2" || fake.putBody != "hello" {
		t.Fatalf("region %q body %q", fake.putRegion, fake.putBody)
	}
	if fake.headCalls != 0 {
		t.Fatal("default copy should not need a HEAD")
	}
}

func TestHTTPCopyRefusesToOverwrite(t *testing.T) {
	fake := &cliS3{location: "eu-west-2", putErr: apiFailure("PutObject", "PreconditionFailed",
		"At least one of the pre-conditions you specified did not hold")}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", sourceServer(t), "s3://b/dir/")
	if code == 0 {
		t.Fatal("412 must fail")
	}
	want := "Error: Destination exists: s3://b/dir/file.txt. Nothing was overwritten. Use --overwrite to replace it."
	if !strings.Contains(stderr, want+"\n") {
		t.Fatalf("stderr:\n%s", stderr)
	}
	if strings.Count(stderr, "Error:") != 1 {
		t.Fatalf("error printed more than once:\n%s", stderr)
	}
}

func TestHTTPCopyOverwriteUsesHeadETag(t *testing.T) {
	fake := &cliS3{location: "eu-west-2", headObjectTag: `"abc"`}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", "--overwrite", sourceServer(t), "s3://b/dir/file.txt")
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	if sdkaws.ToString(fake.put.IfMatch) != `"abc"` || fake.put.IfNoneMatch != nil {
		t.Fatalf("conditions: IfMatch %v IfNoneMatch %v", fake.put.IfMatch, fake.put.IfNoneMatch)
	}
}

func TestHTTPCopyOverwriteDeniedHeadFallsBackWithWarning(t *testing.T) {
	fake := &cliS3{location: "eu-west-2", headObjectErr: apiFailure("HeadObject", "Forbidden", "")}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", "--overwrite", sourceServer(t), "s3://b/dir/file.txt")
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	if fake.put.IfMatch != nil || fake.put.IfNoneMatch != nil {
		t.Fatalf("expected unconditional upload: %+v", fake.put)
	}
	if !strings.Contains(stderr, "Warning:") || !strings.Contains(stderr, "s3://b/dir/file.txt") {
		t.Fatalf("warning missing:\n%s", stderr)
	}
}

func TestHTTPCopyRegionFlagSkipsLookup(t *testing.T) {
	fake := &cliS3{location: "eu-west-2"}
	code, _, stderr := runCLI(t, fake, "http-copy", "--allow-private-network", "--region", "ap-south-1", sourceServer(t), "s3://b/f.txt")
	if code != 0 || fake.putRegion != "ap-south-1" {
		t.Fatalf("code %d region %q: %s", code, fake.putRegion, stderr)
	}
}

func TestCLIMessageKeepsPartialCreationContext(t *testing.T) {
	denied := apiFailure("PutPublicAccessBlock", "AccessDenied", "Access Denied")
	got := cliMessage(fmt.Errorf("wrapped: %w", &awsClient.PartialBucketCreationError{Bucket: "b", Err: denied}))
	if !strings.Contains(got, `bucket "b" was created`) || !strings.Contains(got, "s3:PutBucketPublicAccessBlock") || strings.Contains(got, "operation error") {
		t.Fatalf("got %q", got)
	}
	if got := cliMessage(errors.New("plain local failure")); got != "plain local failure" {
		t.Fatalf("non-AWS error changed: %q", got)
	}
}
