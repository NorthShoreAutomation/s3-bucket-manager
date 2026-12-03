package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// accessS3 is a bucket-scoped key: it may be denied bucket listing, lists
// one folder, and answers probes with configurable errors. It records every
// probe request.
type accessS3 struct {
	awsClient.S3API
	mu              sync.Mutex
	listBucketsErr  error
	listErr         map[string]error // by bucket
	headErr         error
	putErr          error
	deleteErr       error
	publicBlockErr  error
	policyErr       error
	heads, puts     []string
	deletes         []*s3.DeleteObjectInput
	putInputs       []*s3.PutObjectInput
	regions         map[string]string
	listings        int
	listInputs      []*s3.ListObjectsV2Input
	locationLookups int
}

func newAccessS3() *accessS3 {
	return &accessS3{
		putErr:    awstest.Err("S3", "PutObject", 404, "NoSuchKey", "NoSuchKey"),
		deleteErr: awstest.Err("S3", "DeleteObject", 404, "NoSuchKey", "NoSuchKey"),
		listErr:   map[string]error{},
		regions:   map[string]string{},
	}
}

func (s *accessS3) ListBuckets(context.Context, *s3.ListBucketsInput, ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	if s.listBucketsErr != nil {
		return nil, s.listBucketsErr
	}
	return &s3.ListBucketsOutput{Buckets: []s3types.Bucket{{Name: sdkaws.String("listed")}}}, nil
}

func (s *accessS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listings++
	s.listInputs = append(s.listInputs, in)
	if err := s.listErr[sdkaws.ToString(in.Bucket)]; err != nil {
		return nil, err
	}
	prefix := sdkaws.ToString(in.Prefix)
	return &s3.ListObjectsV2Output{
		CommonPrefixes: []s3types.CommonPrefix{{Prefix: sdkaws.String(prefix + "sub/")}},
		Contents:       []s3types.Object{{Key: sdkaws.String(prefix + "report.pdf"), Size: sdkaws.Int64(10)}},
	}, nil
}

func (s *accessS3) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heads = append(s.heads, sdkaws.ToString(in.Key))
	if s.headErr != nil {
		return nil, s.headErr
	}
	return &s3.HeadObjectOutput{}, nil
}

func (s *accessS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts = append(s.puts, sdkaws.ToString(in.Key))
	s.putInputs = append(s.putInputs, in)
	if s.putErr != nil {
		return nil, s.putErr
	}
	return &s3.PutObjectOutput{}, nil
}

func (s *accessS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes = append(s.deletes, in)
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}
	return &s3.DeleteObjectOutput{}, nil
}

func (s *accessS3) HeadBucket(context.Context, *s3.HeadBucketInput, ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	return &s3.HeadBucketOutput{}, nil
}

func (s *accessS3) GetBucketLocation(_ context.Context, in *s3.GetBucketLocationInput, _ ...func(*s3.Options)) (*s3.GetBucketLocationOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locationLookups++
	region := s.regions[sdkaws.ToString(in.Bucket)]
	if region == "" {
		region = "us-west-2"
	}
	return &s3.GetBucketLocationOutput{LocationConstraint: s3types.BucketLocationConstraint(region)}, nil
}

func (s *accessS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	if s.policyErr != nil {
		return nil, s.policyErr
	}
	return nil, awstest.Denied("S3", "GetBucketPolicy", "s3:GetBucketPolicy")
}

func (s *accessS3) GetPublicAccessBlock(context.Context, *s3.GetPublicAccessBlockInput, ...func(*s3.Options)) (*s3.GetPublicAccessBlockOutput, error) {
	if s.publicBlockErr != nil {
		return nil, s.publicBlockErr
	}
	return &s3.GetPublicAccessBlockOutput{PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{
		BlockPublicAcls: sdkaws.Bool(true), BlockPublicPolicy: sdkaws.Bool(true), IgnorePublicAcls: sdkaws.Bool(true), RestrictPublicBuckets: sdkaws.Bool(true)}}, nil
}

func (s *accessS3) counts() (heads, puts, deletes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.heads), len(s.puts), len(s.deletes)
}

// deniedCloudWatch denies every statistics read.
type deniedCloudWatch struct{ awsClient.CloudWatchAPI }

func (deniedCloudWatch) GetMetricStatistics(context.Context, *cloudwatch.GetMetricStatisticsInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricStatisticsOutput, error) {
	return nil, awstest.Denied("CloudWatch", "GetMetricStatistics", "cloudwatch:GetMetricStatistics")
}

// selfReadIAM returns an s3m policy for the caller and denies user listing.
type selfReadIAM struct {
	awsClient.IAMAPI
	policy string
}

func (s selfReadIAM) GetUserPolicy(context.Context, *iam.GetUserPolicyInput, ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	if s.policy == "" {
		return nil, awstest.Denied("IAM", "GetUserPolicy", "iam:GetUserPolicy")
	}
	return &iam.GetUserPolicyOutput{PolicyDocument: sdkaws.String(s.policy)}, nil
}

func (selfReadIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	return nil, awstest.Denied("IAM", "ListUsers", "iam:ListUsers")
}

// accessApp is an App with a bucket-scoped client, sized and driven through
// Update. Messages a step produces can be fed back with feed.
type accessApp struct {
	t   *testing.T
	app App
}

func newAccessApp(t *testing.T, s *accessS3, iamAPI awsClient.IAMAPI) *accessApp {
	t.Helper()
	if iamAPI == nil {
		iamAPI = selfReadIAM{}
	}
	client := &awsClient.Client{S3: s, IAM: iamAPI, CloudWatch: deniedCloudWatch{}, Region: "us-east-1",
		Account: "111122223333", Profile: "work", CallerARN: "arn:aws:iam::111122223333:user/restricted"}
	a := &accessApp{t: t, app: NewApp(client)}
	a.step(tea.WindowSizeMsg{Width: 100, Height: 40})
	return a
}

func (a *accessApp) step(msg tea.Msg) tea.Cmd { return step(&a.app, msg) }

// feed runs cmd and feeds every message it yields back into Update, until
// no command is left. Spinner and cursor ticks are dropped.
func (a *accessApp) feed(cmd tea.Cmd) {
	queue := drain(cmd)
	for i := 0; i < len(queue) && i < 200; i++ {
		switch queue[i].(type) {
		case tea.BatchMsg:
			continue
		}
		if isTick(unstamp(queue[i])) {
			continue
		}
		queue = append(queue, drain(a.step(queue[i]))...)
	}
}

func (a *accessApp) view() string { return ansi.Strip(a.app.View()) }

// body is the view without the header, which shows the test account number.
func (a *accessApp) body() string {
	_, rest, _ := strings.Cut(a.view(), "\n")
	return rest
}

func (a *accessApp) typeText(text string) { typeText(&a.app, text) }

// openBucket puts bucket under the cursor and opens it through Enter.
func (a *accessApp) openBucket(name string) {
	a.app.buckets.loading = false
	setBuckets(&a.app.buckets, []bucketItem{{name: name, region: "us-west-2"}}...)
	a.app.buckets.list.cursor = 0
	a.feed(a.step(key("enter")))
}

func TestProbesRunOnceAfterAListingAndAgainOnR(t *testing.T) {
	s := newAccessS3()
	s.policyErr = awstest.Err("S3", "GetBucketPolicy", 404, "NoSuchBucketPolicy", "NoSuchBucketPolicy")
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	heads, puts, deletes := s.counts()
	if heads != 1 || puts != 1 || deletes != 1 {
		t.Fatalf("probes after opening: %d head, %d put, %d delete", heads, puts, deletes)
	}
	if s.heads[0] != "report.pdf" {
		t.Fatalf("download probe targeted %v, want the listed file", s.heads)
	}
	put := s.putInputs[0]
	if !strings.HasPrefix(s.puts[0], ".s3m-probe-") {
		t.Fatalf("upload probe key = %q, want a random probe key", s.puts[0])
	}
	if sdkaws.ToString(put.IfMatch) != "00000000000000000000000000000000" || put.IfNoneMatch != nil || put.Body != nil {
		t.Fatal("upload probe must be an empty put with the impossible If-Match ETag")
	}
	if key := sdkaws.ToString(s.deletes[0].Key); !strings.HasPrefix(key, ".s3m-probe-") || sdkaws.ToString(s.deletes[0].IfMatch) != "00000000000000000000000000000000" {
		t.Fatalf("delete probe = %q If-Match %q", key, sdkaws.ToString(s.deletes[0].IfMatch))
	}
	for _, c := range probeCapabilities {
		assertState(t, a.app.access, "bucket-a", "", c, stateAllowed, sourceProbe)
	}

	// Listing the same folder again sends no probes.
	a.feed(a.app.buckets.loadBrowse())
	if h, p, d := s.counts(); h != 1 || p != 1 || d != 1 {
		t.Fatalf("probes repeated: %d head, %d put, %d delete", h, p, d)
	}
	// A subfolder is probed separately, under its own prefix.
	a.feed(a.step(key("enter"))) // focus is on sub/
	if h, p, d := s.counts(); h != 2 || p != 2 || d != 2 {
		t.Fatalf("subfolder probes: %d head, %d put, %d delete", h, p, d)
	}
	if key := sdkaws.ToString(s.deletes[1].Key); !strings.HasPrefix(key, "sub/.s3m-probe-") {
		t.Fatalf("subfolder delete probe key = %q", key)
	}
	// r re-runs them.
	a.feed(a.step(key("r")))
	if h, p, d := s.counts(); h != 3 || p != 3 || d != 3 {
		t.Fatalf("r did not re-probe: %d head, %d put, %d delete", h, p, d)
	}
	if got := a.app.accessSummary().String(); got != "Read + Write" {
		t.Fatalf("summary = %q", got)
	}
}

func TestProbesNeverRunAfterAFailedListingOrOnTheBucketList(t *testing.T) {
	s := newAccessS3()
	s.listErr["bucket-a"] = awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket")
	a := newAccessApp(t, s, nil)
	a.feed(a.app.buckets.init())
	if h, p, d := s.counts(); h+p+d != 0 {
		t.Fatalf("bucket list probed: %d head, %d put, %d delete", h, p, d)
	}
	a.openBucket("bucket-a")
	if h, p, d := s.counts(); h+p+d != 0 {
		t.Fatalf("failed listing probed: %d head, %d put, %d delete", h, p, d)
	}
	assertState(t, a.app.access, "bucket-a", "", capListFiles, stateDenied, sourceProbe)
}

func TestProbeDenialsAndDeleteUnknownWhenDownloadDenied(t *testing.T) {
	s := newAccessS3()
	s.headErr = awstest.Err("S3", "HeadObject", 403, "Forbidden", "Forbidden")
	s.deleteErr = awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	assertState(t, a.app.access, "bucket-a", "", capDownload, stateDenied, sourceProbe)
	assertState(t, a.app.access, "bucket-a", "", capShare, stateDenied, sourceProbe)
	// If-Match needs read permission: with Download denied the upload probe
	// would deny write-only keys falsely, so it is not sent.
	if _, p, _ := s.counts(); p != 0 {
		t.Fatalf("upload probed with Download denied: %d puts", p)
	}
	assertState(t, a.app.access, "bucket-a", "", capUpload, stateUnknown, sourceNone)
	assertState(t, a.app.access, "bucket-a", "", capNewFolder, stateUnknown, sourceNone)
	assertState(t, a.app.access, "bucket-a", "", capDelete, stateUnknown, sourceNone)

	// With Download allowed, denied upload and delete probes are denials.
	s2 := newAccessS3()
	s2.putErr = awstest.Denied("S3", "PutObject", "s3:PutObject")
	s2.deleteErr = awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	b := newAccessApp(t, s2, nil)
	b.openBucket("bucket-a")
	if h, p, _ := s2.counts(); h != 1 || p != 1 {
		t.Fatalf("probes: %d head, %d put", h, p)
	}
	assertState(t, b.app.access, "bucket-a", "", capUpload, stateDenied, sourceProbe)
	assertState(t, b.app.access, "bucket-a", "", capNewFolder, stateDenied, sourceProbe)
	assertState(t, b.app.access, "bucket-a", "", capDelete, stateDenied, sourceProbe)
	if got := b.app.accessSummary().String(); got != "Read (no upload)" {
		t.Fatalf("summary = %q", got)
	}
}

func TestUploadProbeWaitsForDownload(t *testing.T) {
	// Download inconclusive (404 on the listed file): Upload stays unknown.
	s := newAccessS3()
	s.headErr = awstest.Err("S3", "HeadObject", 404, "NotFound", "NotFound")
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	if h, p, _ := s.counts(); h != 1 || p != 0 {
		t.Fatalf("probes with Download unknown: %d head, %d put", h, p)
	}
	assertState(t, a.app.access, "bucket-a", "", capUpload, stateUnknown, sourceNone)
}

func TestEmptyFolderProbesUploadOnlyWhenDownloadIsKnown(t *testing.T) {
	empty := browseLoadedMsg{bucket: "bucket-a", items: []awsClient.BrowseItem{{Name: "sub", Key: "sub/", IsFolder: true}}}
	setup := func(s *accessS3) *accessApp {
		a := newAccessApp(t, s, nil)
		a.app.buckets.loading = false
		setBuckets(&a.app.buckets, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
		a.app.buckets.mode = bucketDetail
		empty.request = a.app.buckets.browseLoad.next()
		return a
	}
	// Nothing known: Download cannot be probed without a file, so neither is Upload.
	s := newAccessS3()
	a := setup(s)
	a.feed(a.step(empty))
	if h, p, d := s.counts(); h != 0 || p != 0 || d != 1 {
		t.Fatalf("probes without a listed file: %d head, %d put, %d delete", h, p, d)
	}
	assertState(t, a.app.access, "bucket-a", "", capDownload, stateUnknown, sourceNone)
	assertState(t, a.app.access, "bucket-a", "", capUpload, stateUnknown, sourceNone)

	// Download already known allowed: the empty folder probes Upload too.
	s2 := newAccessS3()
	b := setup(s2)
	b.app.access.observeSuccess("bucket-a", "", capDownload)
	b.feed(b.step(empty))
	if h, p, d := s2.counts(); h != 0 || p != 1 || d != 1 {
		t.Fatalf("probes with Download known: %d head, %d put, %d delete", h, p, d)
	}
	assertState(t, b.app.access, "bucket-a", "", capUpload, stateAllowed, sourceProbe)
	assertState(t, b.app.access, "bucket-a", "", capNewFolder, stateAllowed, sourceProbe)
}

const rwPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket","s3:AbortMultipartUpload","s3:ListMultipartUploadParts","s3:ListBucketMultipartUploads"],"Resource":["arn:aws:s3:::managed-bucket","arn:aws:s3:::managed-bucket/*"]},{"Sid":"s3m1","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::read-bucket","arn:aws:s3:::read-bucket/*"]},{"Sid":"s3mSelfRead","Effect":"Allow","Action":["iam:GetUserPolicy","iam:ListUserPolicies","iam:GetUser"],"Resource":"arn:aws:iam::*:user/${aws:username}"}]}`

// Only what the s3m policy grants skips a probe. A denial recorded with the
// policy as its source (RecordPolicy no longer writes one, but record
// accepts it) is still checked: another policy may grant the action.
// Review: #97 comment 4785342437.
func TestPolicyDenialDoesNotSkipTheProbe(t *testing.T) {
	isolateConfig(t)
	s := newAccessS3()
	s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	a := newAccessApp(t, s, selfReadIAM{policy: rwPolicy})
	a.feed(a.app.Init())
	a.app.access.record("managed-bucket", "", capDelete, stateDenied, sourcePolicy, "Read + Write")
	a.app.buckets.list.cursor = 0
	a.feed(a.step(key("enter")))
	if a.app.buckets.currentBucketName() != "managed-bucket" {
		t.Fatalf("did not open managed-bucket: %q", a.app.buckets.currentBucketName())
	}
	if h, p, d := s.counts(); h+p != 0 || d != 1 {
		t.Fatalf("probes: %d head, %d put, %d delete; want only the Delete probe", h, p, d)
	}
}

func TestOwnPolicyFeedsHeaderAndDetails(t *testing.T) {
	isolateConfig(t)
	s := newAccessS3()
	s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	a := newAccessApp(t, s, selfReadIAM{policy: rwPolicy})
	a.feed(a.app.Init())

	if level, ok := a.app.access.policyLevel("managed-bucket"); !ok || level != model.PermReadWrite {
		t.Fatalf("policy level = %v %v", level, ok)
	}
	a.app.buckets.list.cursor = 0
	a.feed(a.step(key("enter")))
	if a.app.buckets.currentBucketName() != "managed-bucket" || a.app.buckets.mode != bucketDetail {
		t.Fatalf("did not open managed-bucket: %q mode %d", a.app.buckets.currentBucketName(), a.app.buckets.mode)
	}
	// Probes skip what the policy grants. Delete is not granted by the s3m
	// policy, but another policy may grant it, so it is probed.
	if h, p, d := s.counts(); h+p != 0 || d != 1 {
		t.Fatalf("probes: %d head, %d put, %d delete", h, p, d)
	}
	view := a.view()
	if !strings.Contains(strings.Split(view, "\n")[0], "restricted · Read + Write · profile") {
		t.Fatalf("header:\n%s", view)
	}
	a.step(key("tab"))
	a.step(key("tab"))
	view = a.view()
	if !strings.Contains(view, "YOUR ACCESS") {
		t.Fatalf("Details missing YOUR ACCESS:\n%s", view)
	}
	for _, row := range [][2]string{
		{"Upload", "allowed (policy: Read + Write)"},
		{"Delete", "allowed (probe,"},
		{"Change public access", "not permitted (bucket policy not readable)"},
	} {
		if !hasRow(view, row[0], row[1]) {
			t.Fatalf("Details missing row %q:\n%s", row, view)
		}
	}
	// Details shows the account on purpose; nothing else may.
	assertNoRawIdentifiers(t, strings.ReplaceAll(a.body(), "111122223333", ""))
}

func TestOwnAccessUnavailableMakesNoClaims(t *testing.T) {
	a := newAccessApp(t, newAccessS3(), selfReadIAM{}) // GetUserPolicy denied
	a.step(ownAccessMsg{err: &awsClient.OwnAccessUnavailableError{Reason: "could not read own s3m policy", Err: awstest.Denied("IAM", "GetUserPolicy", "iam:GetUserPolicy")}})
	a.step(ownAccessMsg{err: &awsClient.OwnAccessUnavailableError{Reason: "credentials belong to an assumed role, not an IAM user"}})
	a.step(ownAccessMsg{access: awsClient.OwnAccess{Username: "plain", Managed: false}})
	for key, entry := range a.app.access.entries {
		if entry.source == sourcePolicy {
			t.Fatalf("policy claim without a managed policy: %v %v", key, entry)
		}
	}
	if len(a.app.access.policyLevels) != 0 {
		t.Fatalf("policy levels = %v", a.app.access.policyLevels)
	}
	if strings.Contains(strings.Split(a.view(), "\n")[0], "Read") {
		t.Fatalf("header claims a level:\n%s", a.view())
	}
}

func writeRecent(t *testing.T, config string, buckets ...recentBucket) {
	t.Helper()
	raw, err := json.Marshal(recentFile{Version: 1, Profiles: map[string][]recentBucket{recentKey("111122223333", "work"): buckets}})
	if err != nil {
		t.Fatal(err)
	}
	writeRecentFile(t, config, raw)
}

func bucketNames(items []bucketItem) []string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.name
	}
	return names
}

func TestBucketListWithoutListAllMyBuckets(t *testing.T) {
	config, home := isolateConfig(t)
	writeRecent(t, config, recentBucket{"recent-one", "eu-west-1"}, recentBucket{"managed-bucket", "us-west-2"})
	s := newAccessS3()
	s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	s.regions["read-bucket"] = "ap-southeast-2"
	a := newAccessApp(t, s, selfReadIAM{policy: rwPolicy})
	a.feed(a.app.Init())

	if got := bucketNames(a.app.buckets.items); fmt.Sprint(got) != "[managed-bucket read-bucket recent-one]" {
		t.Fatalf("buckets = %v", got)
	}
	regions := map[string]string{}
	for _, item := range a.app.buckets.items {
		regions[item.name] = item.region
	}
	if regions["read-bucket"] != "ap-southeast-2" || regions["managed-bucket"] != "us-west-2" || regions["recent-one"] != "eu-west-1" {
		t.Fatalf("regions = %v", regions)
	}
	view := a.view()
	for _, want := range []string{noteFromBoth, "ACCESS", "Read + Write", "o open by name"} {
		if !strings.Contains(view, want) {
			t.Fatalf("list missing %q:\n%s", want, view)
		}
	}
	for _, banned := range []string{"Error:", "No buckets found"} {
		if strings.Contains(view, banned) {
			t.Fatalf("list shows %q:\n%s", banned, view)
		}
	}
	assertNoRawIdentifiers(t, a.body())
	assertState(t, a.app.access, "", "", capListBuckets, stateDenied, sourceDeduced)
	assertEmptyDir(t, home)
}

func TestBucketListSourceNotes(t *testing.T) {
	cases := []struct {
		name   string
		policy string
		recent []recentBucket
		note   string
	}{
		{"policy", rwPolicy, nil, noteFromPolicy},
		{"recent", "", []recentBucket{{"recent-one", "eu-west-1"}}, noteFromRecent},
		{"none", "", nil, noteNoSource},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, _ := isolateConfig(t)
			if tc.recent != nil {
				writeRecent(t, config, tc.recent...)
			}
			s := newAccessS3()
			s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
			a := newAccessApp(t, s, selfReadIAM{policy: tc.policy})
			a.feed(a.app.Init())
			view := a.view()
			lines := strings.Split(view, "\n")
			if tc.note == noteNoSource {
				// Nothing to list: a permission notice and the o hint.
				if !strings.Contains(view, "List buckets not permitted") || !strings.Contains(view, "Press  o  to open a bucket by name") {
					t.Fatalf("empty fallback:\n%s", view)
				}
			} else if len(lines) < 4 || !strings.Contains(lines[2]+lines[3], tc.note) {
				t.Fatalf("note under the title should be %q:\n%s", tc.note, view)
			}
			if tc.note == noteNoSource && (len(a.app.buckets.items) != 0 || strings.Contains(view, "Error")) {
				t.Fatalf("empty fallback:\n%s", view)
			}
			assertNoRawIdentifiers(t, a.body())
		})
	}
}

func TestOpenByNameOpensAndRemembers(t *testing.T) {
	config, home := isolateConfig(t)
	s := newAccessS3()
	s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	s.regions["typed-bucket"] = "eu-central-1"
	a := newAccessApp(t, s, nil)
	a.feed(a.app.Init())

	a.step(key("o"))
	if a.app.buckets.mode != bucketsOpenByName || !strings.Contains(a.view(), "Open bucket") {
		t.Fatalf("o did not open the dialog:\n%s", a.view())
	}
	a.typeText("Bad_Name")
	a.step(key("enter"))
	if a.app.buckets.errs.get(errOpen) == nil || a.app.buckets.mode != bucketsOpenByName {
		t.Fatal("invalid name accepted")
	}
	a.app.buckets.openInput.SetValue("")
	a.typeText("typed-bucket")
	a.feed(a.step(key("enter")))
	if a.app.buckets.mode != bucketDetail || a.app.buckets.currentBucketName() != "typed-bucket" {
		t.Fatalf("bucket not opened: mode %d %q", a.app.buckets.mode, a.app.buckets.currentBucketName())
	}
	if region := a.app.buckets.currentItem().region; region != "eu-central-1" {
		t.Fatalf("region = %q", region)
	}
	if got := loadRecent("111122223333", "work"); len(got) != 1 || got[0] != (recentBucket{"typed-bucket", "eu-central-1"}) {
		t.Fatalf("recent = %v", got)
	}
	info, err := os.Stat(filepath.Join(config, "s3m", "recent.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("store: %v %v", info, err)
	}
	assertEmptyDir(t, home)

	// Leaving shows it in the list, remembered.
	a.feed(a.step(key("esc")))
	if got := bucketNames(a.app.buckets.items); fmt.Sprint(got) != "[typed-bucket]" || !strings.Contains(a.view(), noteFromRecent) {
		t.Fatalf("after leaving: %v\n%s", got, a.view())
	}
}

func TestOpenByNameIsAvailableWhenListingWorks(t *testing.T) {
	isolateConfig(t)
	a := newAccessApp(t, newAccessS3(), nil)
	a.feed(a.app.Init())
	if got := bucketNames(a.app.buckets.items); fmt.Sprint(got) != "[listed]" {
		t.Fatalf("buckets = %v", got)
	}
	if strings.Contains(a.view(), noteNoSource) || !strings.Contains(a.view(), "o open by name") {
		t.Fatalf("list:\n%s", a.view())
	}
	a.step(key("o"))
	if a.app.buckets.mode != bucketsOpenByName {
		t.Fatal("o unavailable when listing works")
	}
}

func TestDeniedOrMissingBucketIsForgotten(t *testing.T) {
	for name, err := range map[string]error{
		"denied":  awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"),
		"missing": awstest.Err("S3", "ListObjectsV2", 404, "NoSuchBucket", "NoSuchBucket"),
	} {
		t.Run(name, func(t *testing.T) {
			config, _ := isolateConfig(t)
			writeRecent(t, config, recentBucket{"gone", "us-west-2"}, recentBucket{"kept", "us-west-2"})
			s := newAccessS3()
			s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
			s.listErr["gone"] = err
			a := newAccessApp(t, s, nil)
			a.feed(a.app.Init())
			if got := bucketNames(a.app.buckets.items); fmt.Sprint(got) != "[gone kept]" {
				t.Fatalf("buckets = %v", got)
			}
			a.feed(a.step(key("enter")))
			if got := loadRecent("111122223333", "work"); len(got) != 1 || got[0].Name != "kept" {
				t.Fatalf("recent = %v", got)
			}
			a.feed(a.step(key("esc")))
			if got := bucketNames(a.app.buckets.items); fmt.Sprint(got) != "[kept]" {
				t.Fatalf("buckets after leaving = %v", got)
			}
		})
	}
}

func TestDirectBucketIsRemembered(t *testing.T) {
	isolateConfig(t)
	s := newAccessS3()
	client := &awsClient.Client{S3: s, IAM: selfReadIAM{}, CloudWatch: deniedCloudWatch{}, Region: "us-east-1", Account: "111122223333", Profile: "work"}
	app := NewAppForBucket(context.Background(), client, "direct-bucket")
	a := &accessApp{t: t, app: app}
	a.step(tea.WindowSizeMsg{Width: 100, Height: 40})
	a.feed(a.app.Init())
	if got := loadRecent("111122223333", "work"); len(got) != 1 || got[0].Name != "direct-bucket" {
		t.Fatalf("recent = %v", got)
	}
}

func TestMetadataErrorsAreRecorded(t *testing.T) {
	isolateConfig(t)
	s := newAccessS3()
	s.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	s.publicBlockErr = awstest.Denied("S3", "GetPublicAccessBlock", "s3:GetBucketPublicAccessBlock")
	client := &awsClient.Client{S3: s, IAM: selfReadIAM{}, CloudWatch: deniedCloudWatch{}, Region: "us-east-1", Account: "111122223333", Profile: "work"}
	a := &accessApp{t: t, app: NewAppForBucket(context.Background(), client, "direct-bucket")}
	a.step(tea.WindowSizeMsg{Width: 100, Height: 40})
	a.feed(a.app.Init())
	access := a.app.access
	assertState(t, access, "", "", capListBuckets, stateDenied, sourceDeduced)
	assertState(t, access, "direct-bucket", "", capReadPublic, stateDenied, sourceObserved)
	assertState(t, access, "direct-bucket", "", capChangePublic, stateDenied, sourceDeduced)
	assertState(t, access, "", "", capManageUsers, stateDenied, sourceDeduced)
	if note := statsUnavailable(a.app.buckets.currentItem()); !strings.Contains(note, "cloudwatch:GetMetricStatistics") {
		t.Fatalf("stats note = %q", note)
	}
	a.step(key("tab"))
	a.step(key("tab"))
	view := a.view()
	if !strings.Contains(view, "cloudwatch:GetMetricStatistics") || !hasRow(view, "Read public settings", "not permitted (s3:GetBucket") {
		t.Fatalf("Details missing the denied stats or public-settings row:\n%s", view)
	}
}

func TestActionResultsUpdateTheRecord(t *testing.T) {
	a := newAccessApp(t, newAccessS3(), nil)
	a.app.buckets.loading = false
	setBuckets(&a.app.buckets, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
	a.app.buckets.mode = bucketDetail
	a.app.buckets.browsePrefix = "docs/"
	access := a.app.access

	a.step(bucketErrorMsg{err: awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"), kind: errDelete})
	assertState(t, access, "bucket-a", "docs/", capDelete, stateDenied, sourceObserved)
	a.step(uploadDoneMsg{filename: "docs/new.txt"})
	assertState(t, access, "bucket-a", "docs/", capUpload, stateAllowed, sourceObserved)
	a.step(downloadDoneMsg{filename: "a", path: "/tmp/a"})
	assertState(t, access, "bucket-a", "docs/", capDownload, stateAllowed, sourceObserved)
	a.step(urlUploadErrMsg{Err: awstest.Denied("S3", "PutObject", "s3:PutObject")})
	assertState(t, access, "bucket-a", "docs/", capUpload, stateDenied, sourceObserved)
	a.step(bucketErrorMsg{err: awstest.Denied("S3", "PutObject", "s3:PutObject"), kind: errFolder, bucket: "bucket-a"})
	assertState(t, access, "bucket-a", "docs/", capNewFolder, stateDenied, sourceObserved)
	a.step(operationDoneMsg{message: "x", bucket: "bucket-a", caps: []capability{capChangePublic}})
	assertState(t, access, "bucket-a", "", capChangePublic, stateAllowed, sourceObserved)
	a.step(bucketErrorMsg{err: awstest.Denied("S3", "CreateBucket", "s3:CreateBucket"), kind: errCreate})
	assertState(t, access, "", "", capCreateBucket, stateDenied, sourceObserved)
	a.step(usersResultMsg{kind: "new-key", username: "u"})
	assertState(t, access, "", "", capManageKeys, stateAllowed, sourceObserved)
	a.step(usersResultMsg{kind: "delete", username: "u", err: awstest.Denied("IAM", "DeleteUser", "iam:DeleteUser")})
	assertState(t, access, "", "", capManageUsers, stateDenied, sourceObserved)
	// Non-denials make no claim.
	a.step(bucketErrorMsg{err: &smithy.GenericAPIError{Code: "InternalError"}, kind: errTransfer})
	assertState(t, access, "bucket-a", "docs/", capDownload, stateAllowed, sourceObserved)
	a.step(sharePreparedMsg{err: awstest.Denied("S3", "GetObject", "s3:GetObject")})
	assertState(t, access, "bucket-a", "docs/", capShare, stateDenied, sourceObserved)
	assertState(t, access, "bucket-a", "docs/", capDownload, stateDenied, sourceObserved)
}

func TestTopBarDropsTheProfileThenTheSummaryNeverTheIdentity(t *testing.T) {
	summary := accessSummary{label: "Read + Write (no delete)", tone: toneGood}
	bar := ansi.Strip(topBarLine(false, "alice", summary, "work", 100))
	if !strings.HasPrefix(bar, "s3m ") || !strings.HasSuffix(bar, "alice · Read + Write (no delete) · profile work") || ansi.StringWidth(bar) != 100 {
		t.Fatalf("top bar = %q", bar)
	}
	if bar := ansi.Strip(topBarLine(false, "alice", summary, "a-long-profile-name", 50)); strings.Contains(bar, "profile") || !strings.HasSuffix(bar, "alice · Read + Write (no delete)") {
		t.Fatalf("narrow top bar = %q", bar)
	}
	if bar := ansi.Strip(topBarLine(false, "a-very-long-identity-name", summary, "work", 40)); !strings.HasSuffix(bar, "a-very-long-identity-name") || strings.Contains(bar, "Read") {
		t.Fatalf("narrowest top bar = %q", bar)
	}
	if bar := ansi.Strip(topBarLine(false, "alice", accessSummary{}, "alice", 60)); strings.TrimSpace(strings.TrimPrefix(bar, "s3m")) != "alice" {
		t.Fatalf("top bar without a summary = %q", bar)
	}
}

func TestOpenByNameEscWhileResolvingLeavesTheListUsable(t *testing.T) {
	isolateConfig(t)
	a := newAccessApp(t, newAccessS3(), nil)
	a.feed(a.app.Init())
	a.step(key("o"))
	a.typeText("typed-bucket")
	resolve := a.step(key("enter"))
	a.step(key("esc"))
	a.feed(resolve)
	if a.app.buckets.mode != bucketsList || a.app.buckets.loading || a.app.buckets.openResolving {
		t.Fatalf("mode %d loading %v resolving %v", a.app.buckets.mode, a.app.buckets.loading, a.app.buckets.openResolving)
	}
	if strings.Contains(a.view(), "Loading") {
		t.Fatalf("list stuck loading:\n%s", a.view())
	}
}

func TestSubfolderUploadProbeIgnoresBucketLevelDownload(t *testing.T) {
	// A prefix-scoped grant can deny GetObject in a subfolder even when the
	// bucket root allows it. The If-Match upload probe needs GetObject, so a
	// bucket-level Download result must not trigger it in the subfolder.
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.app.buckets.loading = false
	setBuckets(&a.app.buckets, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
	a.app.buckets.mode = bucketDetail
	a.app.buckets.browsePrefix = "sub/"
	a.app.access.observeSuccess("bucket-a", "", capDownload)
	a.feed(a.step(browseLoadedMsg{bucket: "bucket-a", prefix: "sub/", items: []awsClient.BrowseItem{{Name: "deeper", Key: "sub/deeper/", IsFolder: true}}}))
	if _, p, _ := s.counts(); p != 0 {
		t.Fatalf("upload probe ran in sub/ on a bucket-level Download result: %d put", p)
	}
	if e := a.app.access.exact("bucket-a", "sub/", capUpload); e.state != stateUnknown {
		t.Fatalf("sub/ upload = %v, want unknown", e.state)
	}
}

// selectedAccessRow is the Access tab row the cursor is on.
func selectedAccessRow(t *testing.T, a App) string {
	t.Helper()
	for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
		if strings.Contains(line, "▸") {
			return line
		}
	}
	t.Fatalf("no selected row:\n%s", ansi.Strip(a.View()))
	return ""
}

// Granting a user access from a folder row keeps the cursor on that folder:
// the new user does not pull it into the users.
func TestAccessUpdateKeepsTheCursorOnItsFolderRow(t *testing.T) {
	a := layoutApp(120, 35)
	a.buckets.errs.clear(errUsers)
	a.buckets.items[0].policyKnown = true
	a.buckets.bucketUsers = []bucketUserItem{{username: "alice", permission: model.PermRead}}
	step(&a, key("tab"))
	step(&a, key("j"))
	step(&a, key("j"))
	if row := selectedAccessRow(t, a); !strings.Contains(row, "public/") {
		t.Fatalf("cursor not on the public/ row: %q", row)
	}
	step(&a, bucketAccessUpdatedMsg{bucket: "demo-media-archive", message: "Applied", users: []model.UserPermission{
		{Username: "alice", Permission: model.PermRead}, {Username: "bob", Permission: model.PermReadWrite}}})
	if row := selectedAccessRow(t, a); !strings.Contains(row, "public/") {
		t.Fatalf("cursor left the public/ row after the update: %q", row)
	}
}

// A refresh error marks user management denied only when nothing was
// updated and the error is a denial of the policy write itself.
// Integration item C.
func TestRefreshErrorRecordsADenialOnlyForTheWrite(t *testing.T) {
	skipped := func(updated int, action string) error {
		cause := fmt.Errorf("could not set policy for user %q: %w", "bob", awstest.Denied("IAM", strings.TrimPrefix(action, "iam:"), action))
		return fmt.Errorf("refresh skipped 1 user (%q) and updated %d: %w", "bob", updated, cause)
	}
	for _, c := range []struct {
		name    string
		count   int
		err     error
		want    accessState
		wantSrc accessSource
	}{
		{"others updated", 1, skipped(1, "iam:PutUserPolicy"), stateAllowed, sourceObserved},
		{"write denied, none updated", 0, skipped(0, "iam:PutUserPolicy"), stateDenied, sourceObserved},
		{"read denied, none updated", 0, skipped(0, "iam:GetUserPolicy"), stateUnknown, sourceNone},
		{"throttled", 0, awstest.APIErr("IAM", "PutUserPolicy", "Throttling", "Rate exceeded"), stateUnknown, sourceNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			a.learn(usersResultMsg{kind: resultRefresh, count: c.count, err: c.err})
			assertState(t, a.access, "", "", capManageUsers, c.want, c.wantSrc)
		})
	}
}

// With a Read s3m policy, Download is granted, so the folder's Download
// probe is skipped. That grant now counts as the Upload probe's read
// prerequisite, so a folder whose upload is allowed is still probed even
// when the bucket root's Upload probe was denied. Review: #111-5.
func TestPolicyReadGrantLetsTheFolderUploadProbeRun(t *testing.T) {
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.app.access.recordPolicy([]model.BucketAccess{{Bucket: "bucket-a", Permission: model.PermRead}})
	a.app.access.record("bucket-a", "", capUpload, stateDenied, sourceProbe, "")
	a.feed(a.app.buckets.checkFolder(bucketItem{name: "bucket-a", region: "us-west-2"}, "x/", true, "x/report.pdf"))
	heads, puts, _ := s.counts()
	if heads != 0 || puts != 1 {
		t.Fatalf("probes in x/: %d head, %d put; want only the Upload probe", heads, puts)
	}
	assertState(t, a.app.access, "bucket-a", "x/", capUpload, stateAllowed, sourceProbe)
}
