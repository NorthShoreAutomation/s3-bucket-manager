package tui

import (
	"context"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// tooBigOnce is a fakeIAM whose first PutUserPolicy per user fails with
// LimitExceeded, so the client writes the policy again without self-read.
func tooBigOnce() *fakeIAM {
	tries := map[string]int{}
	return &fakeIAM{users: []string{"demo-uploader", "reviewer"}, policy: rwPolicy, putUser: func(user string) error {
		tries[user]++
		if tries[user] == 1 {
			return awstest.APIErr("IAM", "PutUserPolicy", "LimitExceeded", "Maximum policy size exceeded")
		}
		return nil
	}}
}

// runApp runs cmd and feeds every message it yields back into a.
func runApp(a *App, cmd tea.Cmd) {
	queue := drain(cmd)
	for i := 0; i < len(queue) && i < 50; i++ {
		if isTick(unstamp(queue[i])) {
			continue
		}
		queue = append(queue, drain(step(a, queue[i]))...)
	}
}

// Integration item B: each TUI write of a user's access shows the
// self-read note when the policy had to leave self-read out.

// keyMakingIAM is a fakeIAM that creates access keys.
type keyMakingIAM struct{ *fakeIAM }

func (k keyMakingIAM) CreateAccessKey(_ context.Context, in *iam.CreateAccessKeyInput, _ ...func(*iam.Options)) (*iam.CreateAccessKeyOutput, error) {
	return &iam.CreateAccessKeyOutput{AccessKey: &iamtypes.AccessKey{UserName: in.UserName, AccessKeyId: sdkaws.String("EXAMPLEKEYID0001"), SecretAccessKey: sdkaws.String("example-secret"), Status: iamtypes.StatusTypeActive}}, nil
}

func TestCreateUserShowsTheSelfReadNote(t *testing.T) {
	m := newUsersModel(&awsClient.Client{IAM: keyMakingIAM{tooBigOnce()}})
	m.width, m.height = 100, 40
	m.list.loading = false
	setUsersMode(&m, usersCreateReview)
	editUsersDraft(&m, func(d *usersDraft) { d.name, d.bucket, d.permission = "new-user", "demo-media-archive", model.PermRead })
	m, cmd := m.update(key("enter"))
	if cmd == nil {
		t.Fatal("Enter did not create the user")
	}
	m, _ = m.update(cmd())
	if m.mode != usersShowCreds {
		t.Fatalf("mode %v, error %v", m.mode, m.errs.get(errUserAction))
	}
	assertNoteShown(t, m.viewCredentials(), awsClient.SelfReadOmittedNote)
}

func TestUserPermissionEditShowsTheSelfReadNote(t *testing.T) {
	fake := tooBigOnce()
	m := newUsersModel(&awsClient.Client{IAM: fake})
	m.width, m.height = 100, 30
	setUsersMode(&m, usersDetailReview)
	m.detail.user = "demo-uploader"
	m.detail.known = true
	m.detail.items = []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}
	editUsersDraft(&m, func(d *usersDraft) {
		d.action, d.bucket, d.old, d.permission = editChange, "files", model.PermRead, model.PermReadWrite
		d.access = []model.BucketAccess{{Bucket: "files", Permission: model.PermReadWrite}}
	})
	m.confirmField.input.SetValue("yes")
	m, cmd := m.update(key("enter"))
	if cmd == nil {
		t.Fatal("Enter did not apply")
	}
	m, _ = m.update(cmd())
	if m.mode != usersDetail {
		t.Fatalf("mode %v", m.mode)
	}
	assertNoteShown(t, m.view(), `"demo-uploader"`)
}

func TestBucketAccessGrantShowsTheSelfReadNote(t *testing.T) {
	a := layoutApp(100, 40)
	a.buckets.client.IAM = tooBigOnce()
	assignScene(&a)
	step(&a, key("j"))
	step(&a, key("enter"))
	step(&a, key("1"))
	if a.buckets.mode != bucketDetailConfirm {
		t.Fatalf("mode %d", a.buckets.mode)
	}
	runApp(&a, step(&a, key("enter")))
	if a.buckets.mode != bucketDetail {
		t.Fatalf("grant did not finish: mode %d\n%s", a.buckets.mode, a.View())
	}
	assertNoteShown(t, a.View(), `"reviewer"`)
}

func TestBucketAccessRemovalShowsTheSelfReadNote(t *testing.T) {
	a := layoutApp(100, 40)
	a.buckets.client.IAM = tooBigOnce()
	accessReadableScene(&a)
	for range 3 { // past the bucket and both folders to the first user
		step(&a, key("j"))
	}
	step(&a, key("x"))
	if a.buckets.mode != bucketDetailConfirmRemoveUser {
		t.Fatalf("mode %d", a.buckets.mode)
	}
	a.buckets.confirm.field.input.SetValue("yes")
	runApp(&a, step(&a, key("enter")))
	if a.buckets.mode != bucketDetail || a.buckets.loading {
		t.Fatalf("removal did not finish: mode %d", a.buckets.mode)
	}
	assertNoteShown(t, a.View(), `"demo-uploader"`)
}

// listFailingIAM saves policies but cannot list users afterwards.
type listFailingIAM struct {
	*fakeIAM
	err error
}

func (f listFailingIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	return nil, f.err
}

// The policy was saved without self-read, then reloading the bucket's
// users failed: the error shows, and so does the self-read note, whether
// the failure is a denial or not. Review: #111-6.
func TestBucketAccessReloadFailureKeepsTheSelfReadNote(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{
		{"throttled", awstest.APIErr("IAM", "ListUsers", "Throttling", "Rate exceeded")},
		{"denied", awstest.Denied("IAM", "ListUsers", "iam:ListUsers")},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 40)
			a.buckets.client.IAM = listFailingIAM{tooBigOnce(), c.err}
			assignScene(&a)
			step(&a, key("j"))
			step(&a, key("enter"))
			step(&a, key("1"))
			runApp(&a, step(&a, key("enter")))
			view := a.View()
			if a.buckets.errs.get(errAccess) == nil {
				t.Fatalf("no reload error:\n%s", view)
			}
			assertNoteShown(t, view, `"reviewer"`)
		})
	}
}

// The self-read note goes inside a permission notice only when that notice
// is the users reload that followed the save; any other denial on Access
// leaves it in its own Note box. Either way it shows once.
// Review: round 3, item 2.
func TestSelfReadNoteStaysOutOfUnrelatedDenials(t *testing.T) {
	a := layoutApp(100, 40)
	a.buckets.client.IAM = tooBigOnce()
	assignScene(&a)
	step(&a, key("j"))
	step(&a, key("enter"))
	step(&a, key("1"))
	runApp(&a, step(&a, key("enter")))
	step(&a, bucketErrorMsg{err: awstest.Denied("S3", "PutBucketPolicy", "s3:PutBucketPolicy"), kind: errOther, bucket: a.buckets.currentBucketName()})
	view := ansi.Strip(a.View())
	if n := strings.Count(view, "Self-read left out"); n != 1 {
		t.Fatalf("self-read note shown %d times:\n%s", n, view)
	}
	lines := strings.Split(view, "\n")
	policy, self := -1, -1
	for i, line := range lines {
		if strings.Contains(line, "s3:PutBucketPolicy") {
			policy = i
		}
		if strings.Contains(line, "Self-read left out") {
			self = i
		}
	}
	if policy < 0 || self < 0 {
		t.Fatalf("notice or note missing:\n%s", view)
	}
	// The note's own box sits above the notice, never inside it.
	if self > policy {
		t.Fatalf("self-read note inside the PutBucketPolicy notice:\n%s", view)
	}
}

// TestSelfReadNoteShowsOnceInTheReloadDenial: the reload denial carries
// the note in its notice, and no second Note box repeats it.
func TestSelfReadNoteShowsOnceInTheReloadDenial(t *testing.T) {
	a := layoutApp(100, 40)
	a.buckets.client.IAM = listFailingIAM{tooBigOnce(), awstest.Denied("IAM", "ListUsers", "iam:ListUsers")}
	assignScene(&a)
	step(&a, key("j"))
	step(&a, key("enter"))
	step(&a, key("1"))
	runApp(&a, step(&a, key("enter")))
	view := ansi.Strip(a.View())
	if n := strings.Count(view, "Self-read left out"); n != 1 {
		t.Fatalf("self-read note shown %d times:\n%s", n, view)
	}
}

// When the reload after the save is denied, the note goes inside that
// denial's notice, below its permission line, and not in a Note box of
// its own above it. Review: round 3, item 2.
func TestSelfReadNoteRendersInsideTheReloadDenial(t *testing.T) {
	a := layoutApp(100, 40)
	a.buckets.client.IAM = listFailingIAM{tooBigOnce(), awstest.Denied("IAM", "ListUsers", "iam:ListUsers")}
	assignScene(&a)
	step(&a, key("j"))
	step(&a, key("enter"))
	step(&a, key("1"))
	runApp(&a, step(&a, key("enter")))
	view := ansi.Strip(a.View())
	denied, self := -1, -1
	for i, line := range strings.Split(view, "\n") {
		if denied < 0 && strings.Contains(line, "iam:ListUsers") {
			denied = i
		}
		if self < 0 && strings.Contains(line, "Self-read left out") {
			self = i
		}
		if strings.Contains(line, "Note") && strings.Contains(line, "─") {
			t.Fatalf("the note has its own box:\n%s", view)
		}
	}
	if denied < 0 || self < 0 {
		t.Fatalf("denial or note missing:\n%s", view)
	}
	if self < denied {
		t.Fatalf("the note is above the reload denial, not inside it:\n%s", view)
	}
}
