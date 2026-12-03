package tui

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

// unreadablePolicyS3 lists and deletes objects but is denied s3:GetBucketPolicy.
type unreadablePolicyS3 struct {
	awsClient.S3API
	folders  map[string][]string // bucket -> top-level folders
	listErr  map[string]error    // bucket -> delimiter listing failure
	objects  []string            // keys under any folder prefix
	deleted  []string
	policyRW int // policy writes; must stay 0
}

func (s *unreadablePolicyS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	bucket := awssdk.ToString(in.Bucket)
	if awssdk.ToString(in.Delimiter) == "/" {
		if err := s.listErr[bucket]; err != nil {
			return nil, err
		}
		out := &s3.ListObjectsV2Output{}
		for _, f := range s.folders[bucket] {
			out.CommonPrefixes = append(out.CommonPrefixes, s3types.CommonPrefix{Prefix: awssdk.String(f)})
		}
		return out, nil
	}
	out := &s3.ListObjectsV2Output{}
	for _, k := range s.objects {
		if strings.HasPrefix(k, awssdk.ToString(in.Prefix)) {
			out.Contents = append(out.Contents, s3types.Object{Key: awssdk.String(k)})
		}
	}
	out.KeyCount = awssdk.Int32(int32(len(out.Contents)))
	return out, nil
}

func (s *unreadablePolicyS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	return nil, awstest.APIErr("S3", "GetBucketPolicy", "AccessDenied", "Access Denied")
}

func (s *unreadablePolicyS3) PutBucketPolicy(context.Context, *s3.PutBucketPolicyInput, ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error) {
	s.policyRW++
	return nil, errors.New("unexpected policy write")
}

func (s *unreadablePolicyS3) DeleteBucketPolicy(context.Context, *s3.DeleteBucketPolicyInput, ...func(*s3.Options)) (*s3.DeleteBucketPolicyOutput, error) {
	s.policyRW++
	return nil, errors.New("unexpected policy delete")
}

func (s *unreadablePolicyS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	s.deleted = append(s.deleted, awssdk.ToString(in.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func (s *unreadablePolicyS3) DeleteObjects(_ context.Context, in *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	for _, o := range in.Delete.Objects {
		s.deleted = append(s.deleted, awssdk.ToString(o.Key))
	}
	return &s3.DeleteObjectsOutput{}, nil
}

func unreadablePolicyApp(stub *unreadablePolicyS3, buckets ...string) *App {
	app := NewApp(&awsClient.Client{S3: stub})
	var items []bucketItem
	for _, b := range buckets {
		items = append(items, bucketItem{name: b, region: "us-west-2"})
	}
	setBuckets(&app.buckets, items...)
	openListed(&app.buckets)
	app.buckets.loading = false
	app.buckets.width = 100
	app.buckets.height = 30
	return &app
}

func TestUnreadablePolicyKeepsPrefixesAsUnknown(t *testing.T) {
	stub := &unreadablePolicyS3{folders: map[string][]string{"bucket-a": {"docs/", "images/"}}}
	app := unreadablePolicyApp(stub, "bucket-a")

	msg := app.buckets.loadPrefixes()()
	if _, ok := msg.(prefixesLoadedMsg); !ok {
		t.Fatalf("unreadable policy must still load prefixes, got %#v", msg)
	}
	step(app, msg)
	m := app.buckets
	if len(m.open.prefixes) != 2 || m.open.prefixes[0].prefix != "docs/" || m.open.prefixes[1].prefix != "images/" {
		t.Fatalf("prefix list dropped: %#v", m.open.prefixes)
	}
	if m.items[m.list.cursor].policyKnown {
		t.Fatal("unreadable policy reported as known")
	}
	if m.errs.last() != nil {
		t.Fatalf("unreadable policy set a sticky error: %v", m.errs.last())
	}

	m.width = 100
	view := ansi.Strip(m.viewAccess())
	for _, want := range []string{`docs/\s+Unknown`, `images/\s+Unknown`, `Bucket\s+Unknown`, `Not permitted`, `bucket policy isn't readable with this key`, `Needs s3:GetBucketPolicy`} {
		if !regexp.MustCompile(want).MatchString(view) {
			t.Fatalf("access view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "No managed public grant") || strings.Contains(view, "RequestID") || strings.Contains(view, "operation error") {
		t.Fatalf("access view claims a state or shows raw error:\n%s", view)
	}

	// The edit guard still blocks changes.
	app.buckets.open.accessCursor = 1
	updated, _ := app.buckets.toggleSelected()
	if updated.errs.get(errAccess) == nil || updated.mode == bucketDetailConfirm {
		t.Fatal("edit guard must block changes while the policy is unknown")
	}
	if stub.policyRW != 0 {
		t.Fatal("policy was written")
	}
}

func TestPrefixListFailureStillReportsError(t *testing.T) {
	stub := &unreadablePolicyS3{listErr: map[string]error{"bucket-a": errors.New("list denied")}}
	app := unreadablePolicyApp(stub, "bucket-a")
	msg := app.buckets.loadPrefixes()()
	if e, ok := msg.(bucketErrorMsg); !ok || e.kind != errPrefixes {
		t.Fatalf("expected prefixes error, got %#v", msg)
	}
	step(app, msg)
	if app.buckets.errs.get(errPrefixes) == nil {
		t.Fatal("real prefix failure was hidden")
	}
}

func TestUnreadablePolicyFolderDeleteReachesConfirm(t *testing.T) {
	stub := &unreadablePolicyS3{objects: []string{"folder/a.txt", "folder/b.txt"}}
	app := unreadablePolicyApp(stub, "bucket-a")
	setBrowse(&app.buckets, []awsClient.BrowseItem{{Name: "folder/", Key: "folder/", IsFolder: true}}...)

	batch, ok := step(app, key("x"))().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("expected spinner and count commands, got %#v", batch)
	}
	counted := batch[1]()
	if _, ok := unstamp(counted).(folderCountedMsg); !ok {
		t.Fatalf("unreadable policy blocked folder delete: %#v", counted)
	}
	step(app, counted)
	if app.buckets.mode != bucketDetailDeleteFolder || app.buckets.bulkDelete.folder.count != 2 {
		t.Fatalf("confirm dialog not shown: mode=%v count=%d", app.buckets.mode, app.buckets.bulkDelete.folder.count)
	}
	if view := app.buckets.view(); !strings.Contains(view, "Public grant status unknown") {
		t.Fatalf("confirm dialog does not say public status is unknown:\n%s", view)
	}

	app.buckets.confirm.field.input.SetValue("folder")
	cmd := step(app, key("enter"))
	done, ok := unstamp(cmd()).(operationDoneMsg)
	if !ok {
		t.Fatalf("folder delete reported failure")
	}
	if !strings.Contains(done.message, "Deleted folder folder/") || !strings.Contains(done.message, "could not check public grants (bucket policy not readable)") {
		t.Fatalf("missing success or warning: %q", done.message)
	}
	if len(stub.deleted) != 2 || stub.policyRW != 0 {
		t.Fatalf("deleted=%v policy writes=%d", stub.deleted, stub.policyRW)
	}
}

func TestUnreadablePolicySelectionDeleteWarnsInsteadOfFailing(t *testing.T) {
	stub := &unreadablePolicyS3{objects: []string{"folder/a.txt", "folder/b.txt"}}
	app := unreadablePolicyApp(stub, "bucket-a")
	setBrowse(&app.buckets, []awsClient.BrowseItem{{Name: "folder/", Key: "folder/", IsFolder: true}, {Name: "file.txt", Key: "file.txt"}}...)
	app.buckets.files.selected = map[string]bool{"folder/": true, "file.txt": true}
	enterMode(&app.buckets, bucketDetailDeleteSelection)
	app.buckets.confirm.field.input.SetValue("delete 2 items")

	cmd := step(app, key("enter"))
	if cmd == nil {
		t.Fatal("confirmed deletion queued nothing")
	}
	msg := unstamp(cmd())
	done, ok := msg.(operationDoneMsg)
	if !ok {
		t.Fatalf("selection delete reported failure: %#v", msg)
	}
	if !strings.Contains(done.message, "Deleted 3 objects across 2 selected items") || !strings.Contains(done.message, "could not check public grants (bucket policy not readable)") {
		t.Fatalf("missing success or warning: %q", done.message)
	}
	step(app, done)
	if app.buckets.errs.last() != nil {
		t.Fatalf("warning became an error: %v", app.buckets.errs.last())
	}
}

func TestOpeningAnotherBucketNeverShowsPreviousPrefixes(t *testing.T) {
	stub := &unreadablePolicyS3{
		folders: map[string][]string{"bucket-a": {"a-only/"}},
		listErr: map[string]error{"bucket-b": errors.New("list denied")},
	}
	app := unreadablePolicyApp(stub, "bucket-a", "bucket-b")
	step(app, app.buckets.loadPrefixes()())
	if len(app.buckets.open.prefixes) != 1 {
		t.Fatalf("bucket-a prefixes not loaded: %#v", app.buckets.open.prefixes)
	}

	step(app, key("esc"))
	if app.buckets.mode != bucketsList {
		t.Fatalf("Escape did not leave the bucket: %v", app.buckets.mode)
	}
	if len(app.buckets.open.prefixes) != 0 {
		t.Fatal("leaving the bucket kept its prefixes")
	}
	step(app, key("down"))
	step(app, key("enter"))
	if app.buckets.currentBucketName() != "bucket-b" {
		t.Fatalf("expected bucket-b open, got %q", app.buckets.currentBucketName())
	}
	if len(app.buckets.open.prefixes) != 0 {
		t.Fatalf("bucket-b shows bucket-a prefixes on open: %#v", app.buckets.open.prefixes)
	}
	step(app, app.buckets.loadPrefixes()())
	if len(app.buckets.open.prefixes) != 0 || app.buckets.errs.get(errPrefixes) == nil {
		t.Fatalf("failed bucket-b load: prefixes=%#v err=%v", app.buckets.open.prefixes, app.buckets.errs.last())
	}
	if view := app.buckets.viewAccess(); strings.Contains(view, "a-only/") {
		t.Fatalf("bucket-a prefix shown for bucket-b:\n%s", view)
	}
}
