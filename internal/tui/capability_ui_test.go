package tui

import (
	"context"
	"strings"
	"sync"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// bottomBorder is the last line of the view, where the hints sit.
func bottomBorder(a App) string {
	lines := strings.Split(ansi.Strip(a.View()), "\n")
	return lines[len(lines)-1]
}

func TestHintsHideKnownDeniedActionsAndKeepUnknownOnes(t *testing.T) {
	a := layoutApp(100, 30)
	a.access.Record("demo-media-archive", "clients/acme/", capDelete, stateDenied, sourceProbe, "")
	a.access.Record("demo-media-archive", "clients/acme/", capDownload, stateAllowed, sourceProbe, "")
	hints := bottomBorder(a)
	if strings.Contains(hints, "x delete") {
		t.Fatalf("denied delete still hinted: %q", hints)
	}
	for _, want := range []string{"d download", "u upload", "n folder"} {
		if !strings.Contains(hints, want) {
			t.Fatalf("missing %q (allowed or unknown): %q", want, hints)
		}
	}
	if !strings.HasSuffix(strings.TrimRight(hints, "─╯ "), "? commands") {
		t.Fatalf("? commands is not last: %q", hints)
	}
	// Another folder has its own grant: delete is not hidden there.
	if got := permittedHints([]keyHint{{"x", "delete"}}, screenIDFiles, a.access, "demo-media-archive", "other/"); len(got) != 1 {
		t.Fatalf("delete hidden in another folder: %v", got)
	}
}

func TestPolicyLevelAloneNeverHidesAHint(t *testing.T) {
	a := layoutApp(160, 30)
	a.access.RecordPolicy([]model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermRead}})
	hints := bottomBorder(a)
	for _, want := range []string{"x delete", "u upload", "n folder"} {
		if !strings.Contains(hints, want) {
			t.Fatalf("%q hidden on policy grounds alone: %q", want, hints)
		}
	}
}

func TestCommandsShowThreeStatesAndEnterOnDeniedDoesNotRun(t *testing.T) {
	a := layoutApp(120, 40)
	a.access.Record("demo-media-archive", "clients/acme/", capDelete, stateDenied, sourceObserved, "s3:DeleteObject")
	a.access.Record("demo-media-archive", "clients/acme/", capDownload, stateAllowed, sourceProbe, "")
	step(&a, key("?"))
	plain := ansi.Strip(a.View())
	for _, want := range []string{"Download", "Upload (this computer or URL)   unknown", "Share link                      unknown", "● x", "Delete focused or selected      not permitted (s3:Del"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("Commands missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "Download   not") {
		t.Fatalf("allowed Download carries a note:\n%s", plain)
	}
	for a.commands.items[a.commands.cursor].label != "Delete focused or selected" {
		step(&a, tea.KeyMsg{Type: tea.KeyDown})
	}
	step(&a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.commands != nil || a.buckets.mode != bucketDetail {
		t.Fatalf("denied action ran: mode %v", a.buckets.mode)
	}
	if !strings.Contains(a.buckets.detailMessage, "Delete focused or selected is not permitted") || !strings.Contains(ansi.Strip(a.View()), "not permitted") {
		t.Fatalf("status = %q", a.buckets.detailMessage)
	}
}

func TestAccessTabHidesUserHintsWhenIAMIsDenied(t *testing.T) {
	a := layoutApp(160, 30)
	a.buckets.items[0].policyKnown = true
	a.buckets.clearError("users")
	a.buckets.bucketUsers = []bucketUserItem{{"demo-uploader", model.PermReadWrite}}
	step(&a, tea.KeyMsg{Type: tea.KeyTab})
	if hints := bottomBorder(a); !strings.Contains(hints, "a add user") || !strings.Contains(hints, "x remove") {
		t.Fatalf("hints = %q", hints)
	}
	a.access.Record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
	a.access.Record("demo-media-archive", "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	hints := bottomBorder(a)
	for _, banned := range []string{"a add user", "x remove", "Enter edit"} {
		if strings.Contains(hints, banned) {
			t.Fatalf("%q still hinted: %q", banned, hints)
		}
	}
}

func TestUsersScreensHideDeniedHints(t *testing.T) {
	a := layoutApp(160, 30)
	a.screen = screenUsers
	a.users.loading = false
	a.users.items = []userItem{{name: "alice"}}
	for _, want := range []string{"c create", "K keys", "x delete", "R refresh policies"} {
		if !strings.Contains(bottomBorder(a), want) {
			t.Fatalf("missing %q: %q", want, bottomBorder(a))
		}
	}
	a.access.Record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
	a.access.Record("", "", capManageKeys, stateDenied, sourceObserved, "iam:ListAccessKeys")
	for _, banned := range []string{"c create", "K keys", "x delete", "R refresh"} {
		if strings.Contains(bottomBorder(a), banned) {
			t.Fatalf("%q still hinted: %q", banned, bottomBorder(a))
		}
	}
	a.users.mode = usersKeys
	a.users.detailUser = "alice"
	a.users.keyListKnown = true
	if hints := bottomBorder(a); strings.Contains(hints, "c create key") || strings.Contains(hints, "x delete") {
		t.Fatalf("keys hints = %q", hints)
	}
}

func TestShareWarnsWhenDownloadIsDenied(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	if strings.Contains(ansi.Strip(a.View()), shareDeniedWarning[:30]) {
		t.Fatal("warning shown without a known denial")
	}
	a.buckets.share = nil
	a.access.Record("demo-media-archive", "clients/acme/", capDownload, stateDenied, sourceProbe, "")
	step(&a, key("s"))
	if a.buckets.share == nil {
		t.Fatal("share did not open")
	}
	// The warning is inside the share popup.
	if plain := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(a.buckets.share.View(100, 29)), "│", "")), " "); !strings.Contains(plain, "These credentials can't download here, so a link they sign won't work.") {
		t.Fatalf("share dialog has no warning:\n%s", ansi.Strip(a.View()))
	}
}

// refreshIAM lists two managed users with s3m policies and records the
// policies written back.
type refreshIAM struct {
	awsClient.IAMAPI
	mu  sync.Mutex
	put []string
}

func (*refreshIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	return &iam.ListUsersOutput{Users: []iamtypes.User{{UserName: sdkaws.String("alice")}, {UserName: sdkaws.String("bob")}}}, nil
}

func (*refreshIAM) ListUserTags(context.Context, *iam.ListUserTagsInput, ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	return &iam.ListUserTagsOutput{Tags: []iamtypes.Tag{{Key: sdkaws.String("s3m:managed"), Value: sdkaws.String("true")}}}, nil
}

func (*refreshIAM) GetUserPolicy(context.Context, *iam.GetUserPolicyInput, ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	return &iam.GetUserPolicyOutput{PolicyDocument: sdkaws.String(rwPolicy)}, nil
}

func (r *refreshIAM) PutUserPolicy(_ context.Context, in *iam.PutUserPolicyInput, _ ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.put = append(r.put, sdkaws.ToString(in.UserName))
	return &iam.PutUserPolicyOutput{}, nil
}

func TestRefreshPoliciesNeedsREFRESHAndReportsTheCount(t *testing.T) {
	fake := &refreshIAM{}
	m := newUsersModel(&awsClient.Client{IAM: fake})
	m.loading = false
	m.items = []userItem{{name: "alice"}, {name: "bob"}}
	m.width, m.height = 100, 30
	m, _ = m.update(userKey("R"))
	if m.mode != usersRefreshPolicies {
		t.Fatal("R did not open the review")
	}
	if view := strings.Join(strings.Fields(ansi.Strip(m.view())), " "); !strings.Contains(view, "Re-apply current access for 2 managed users") || !strings.Contains(view, "(adds self-read).") || !strings.Contains(view, "Type REFRESH to confirm") {
		t.Fatalf("review:\n%s", view)
	}
	for _, r := range "refresh" {
		m, _ = m.update(userKey(string(r)))
	}
	var cmd tea.Cmd
	m, cmd = m.update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.mutating || len(fake.put) != 0 {
		t.Fatal("refresh ran without typing REFRESH")
	}
	m.confirmField.input.SetValue("REFRESH")
	m, cmd = m.update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("REFRESH did not start the refresh")
	}
	m, _ = m.update(cmd())
	if len(fake.put) != 2 || m.mode != usersList || m.message != "Refreshed s3m policies for 2 managed users." {
		t.Fatalf("put %v, mode %v, message %q", fake.put, m.mode, m.message)
	}
}
