package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// fakeProfiles builds clients for profiles without AWS and counts sign-ins.
type fakeProfiles struct {
	mu      sync.Mutex
	clients map[string]*awsClient.Client
	errs    map[string]error
	calls   []string
}

func (f *fakeProfiles) newClient(_ context.Context, profile, _ string) (*awsClient.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, profile)
	if err := f.errs[profile]; err != nil {
		return nil, err
	}
	return f.clients[profile], nil
}

func profileApp(t *testing.T) (*accessApp, *fakeProfiles, *awsClient.Client) {
	t.Helper()
	isolateConfig(t)
	a := newAccessApp(t, newAccessS3(), selfReadIAM{policy: rwPolicy})
	a.feed(a.app.Init())
	other := &awsClient.Client{S3: newAccessS3(), IAM: selfReadIAM{}, CloudWatch: deniedCloudWatch{}, Region: "eu-west-1",
		Account: "444455556666", Profile: "other", CallerARN: "arn:aws:iam::444455556666:user/bob"}
	fake := &fakeProfiles{clients: map[string]*awsClient.Client{"other": other}, errs: map[string]error{
		"broken": deniedWithIDs("STS", "GetCallerIdentity", "sts:GetCallerIdentity"),
	}}
	a.app.newClient = fake.newClient
	a.app.listProfiles = func() ([]string, error) { return []string{"default", "broken", "other", "work"}, nil }
	return a, fake, other
}

func TestProfileDialogResolvesIdentitiesLazily(t *testing.T) {
	a, fake, _ := profileApp(t)
	a.feed(a.step(key("p")))
	if a.app.profiles == nil {
		t.Fatal("p did not open the dialog")
	}
	if len(fake.calls) != 0 {
		t.Fatalf("opening the dialog signed in to %v", fake.calls)
	}
	view := a.view()
	for _, want := range []string{"Switch profile", "work", "restricted  (current)", "default", "other"} {
		if !strings.Contains(view, want) {
			t.Fatalf("dialog missing %q:\n%s", want, view)
		}
	}
	// Up from work focuses other: only that profile is resolved.
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyUp}))
	if strings.Join(fake.calls, ",") != "other" || !strings.Contains(a.view(), "bob") {
		t.Fatalf("calls %v\n%s", fake.calls, a.view())
	}
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyUp}))
	view = a.view()
	if !strings.Contains(view, "can't sign in") {
		t.Fatalf("broken profile not explained:\n%s", view)
	}
	assertNoRawIdentifiers(t, strings.ReplaceAll(a.body(), "111122223333", ""))
	// Moving back does not sign in again.
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyDown}))
	if len(fake.calls) != 2 {
		t.Fatalf("calls %v", fake.calls)
	}
}

func TestProfileSwitchSwapsTheClientAndResetsTheSession(t *testing.T) {
	a, _, other := profileApp(t)
	old := a.app.access
	if _, ok := old.PolicyLevel("managed-bucket"); !ok {
		t.Fatal("old session has no policy")
	}
	a.app.buckets.cursor = 0
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyEnter})) // open a bucket in the old session
	// A result from the old client that is still on its way.
	staleOwn := stampCmd(a.app.session, func() tea.Msg {
		return ownAccessMsg{access: awsClient.OwnAccess{Managed: true, Buckets: []model.BucketAccess{{Bucket: "stale", Permission: model.PermRead}}}}
	})
	staleList := stampCmd(a.app.session, func() tea.Msg {
		return bucketsLoadedMsg{buckets: []bucketItem{{name: "stale-bucket"}}, request: a.app.buckets.listRequests.Load() + 1}
	})

	a.feed(a.step(key("p")))
	for a.app.profiles.names[a.app.profiles.cursor] != "other" {
		a.step(tea.KeyMsg{Type: tea.KeyUp})
	}
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyEnter}))
	if a.app.client != other || a.app.buckets.client != other || a.app.users.client != other {
		t.Fatal("client not swapped everywhere")
	}
	if a.app.access == old || a.app.buckets.access != a.app.access || a.app.users.record != a.app.access {
		t.Fatal("access record not reset and shared")
	}
	if _, ok := a.app.access.PolicyLevel("managed-bucket"); ok {
		t.Fatal("old policy carried into the new session")
	}
	if a.app.screen != screenBuckets || a.app.buckets.mode != bucketsList || a.app.profiles != nil {
		t.Fatalf("not back on the bucket list: screen %v mode %v", a.app.screen, a.app.buckets.mode)
	}
	if got := bucketNames(a.app.buckets.items); strings.Join(got, ",") != "listed" {
		t.Fatalf("bucket list not reloaded: %v", got)
	}
	bar := strings.Split(a.view(), "\n")[0]
	if !strings.Contains(bar, "bob · profile other") {
		t.Fatalf("top bar = %q", bar)
	}

	// Results from the old session are dropped.
	a.feed(staleOwn)
	a.feed(staleList)
	if _, ok := a.app.access.PolicyLevel("stale"); ok {
		t.Fatal("stale own-policy result recorded")
	}
	if got := bucketNames(a.app.buckets.items); strings.Join(got, ",") != "listed" {
		t.Fatalf("stale bucket list applied: %v", got)
	}
}

func TestProfileSwitchFailureStaysOnTheCurrentProfile(t *testing.T) {
	a, _, _ := profileApp(t)
	client, access := a.app.client, a.app.access
	a.feed(a.step(key("p")))
	for a.app.profiles.names[a.app.profiles.cursor] != "broken" {
		a.step(tea.KeyMsg{Type: tea.KeyUp})
	}
	a.app.profiles.ident["broken"] = profileOutcome{} // not yet resolved as failing
	a.feed(a.step(tea.KeyMsg{Type: tea.KeyEnter}))
	if a.app.client != client || a.app.access != access || a.app.profiles == nil {
		t.Fatal("a failed switch changed the session")
	}
	view := a.view()
	// The sign-in was denied: a permission notice inside the dialog.
	for _, want := range []string{"Not permitted", "Check identity not permitted", "still on the current profile", "e: Details"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	assertNoRawIdentifiers(t, strings.ReplaceAll(a.body(), "111122223333", ""))
	a.step(key("e"))
	if !a.app.profiles.details || !strings.Contains(a.view(), "GetCallerIdentity") {
		t.Fatalf("e did not show details:\n%s", a.view())
	}
	a.step(tea.KeyMsg{Type: tea.KeyEsc})
	a.step(tea.KeyMsg{Type: tea.KeyEsc})
	if a.app.profiles != nil || a.app.client != client {
		t.Fatal("Esc did not close the dialog")
	}
}

func TestProfileListErrorsStillShowTheCurrentProfile(t *testing.T) {
	a, _, _ := profileApp(t)
	a.app.listProfiles = func() ([]string, error) { return nil, errors.New("permission denied reading config") }
	a.feed(a.step(key("p")))
	if names := a.app.profiles.names; len(names) != 1 || names[0] != "work" {
		t.Fatalf("names = %v", names)
	}
	if !strings.Contains(a.view(), "Some profiles could not be read") {
		t.Fatalf("no note:\n%s", a.view())
	}
}
