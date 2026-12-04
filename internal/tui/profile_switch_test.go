package tui

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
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
		"broken": awstest.Denied("STS", "GetCallerIdentity", "sts:GetCallerIdentity"),
	}}
	a.app.newClient = fake.newClient
	a.app.listProfiles = func() ([]string, error) { return []string{"default", "broken", "other", "work"}, nil }
	return a, fake, other
}

func TestProfileDialogResolvesEveryProfileWhenOpened(t *testing.T) {
	a, fake, _ := profileApp(t)
	noList := newAccessS3()
	noList.listBucketsErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
	fake.clients["default"] = &awsClient.Client{S3: noList, Region: "us-east-1", Account: "777788889999", CallerARN: "arn:aws:sts::777788889999:assumed-role/AWSReservedSSO_Dev_abc/carol"}
	fake.clients["proc"] = &awsClient.Client{S3: newAccessS3(), Region: "us-east-1", Account: "777788889999", CallerARN: "arn:aws:iam::777788889999:user/proc-user"}
	a.app.listProfiles = func() ([]string, error) { return []string{"default", "broken", "mfa", "other", "proc", "work"}, nil }
	a.app.profileInfo = func(_ context.Context, name string) (awsClient.ProfileInfo, error) {
		switch name {
		case "other":
			return awsClient.ProfileInfo{Kind: awsClient.ProfileIAMUser, Region: "eu-west-1"}, nil
		case "proc":
			return awsClient.ProfileInfo{Kind: awsClient.ProfileProcess, Region: "ap-southeast-2", CredentialProcess: true}, nil
		case "mfa":
			return awsClient.ProfileInfo{Kind: awsClient.ProfileRole, NeedsMFA: true}, nil
		}
		return awsClient.ProfileInfo{}, awsClient.ErrProfileNotFound
	}
	a.feed(a.step(key("p")))
	if profilesOf(a.app) == nil {
		t.Fatal("p did not open the dialog")
	}
	// Every profile is checked at once, except the current one (its client is
	// reused), the credential_process one (checked only on switching) and
	// the MFA one.
	calls := append([]string(nil), fake.calls...)
	sort.Strings(calls)
	if strings.Join(calls, ",") != "broken,default,other" {
		t.Fatalf("signed in to %v", calls)
	}
	view := a.view()
	for _, want := range []string{
		"Switch profile",
		"bob · IAM user · eu-west-1 · ✓ can list buckets",
		"AWSReservedSSO_Dev_abc · SSO · us-east-1 · ✗ can't list buckets",
		"✗ can't sign in",
		"role · ✗ needs MFA",
		"process · ap-southeast-2 · checks when you switch",
		"restricted · IAM user · us-east-1 · ✓ can list buckets  (curr",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("dialog missing %q:\n%s", want, view)
		}
	}
	for _, banned := range []string{"444455556666", "777788889999"} {
		if strings.Contains(view, banned) {
			t.Fatalf("dialog shows an account ID:\n%s", view)
		}
	}
	assertNoRawIdentifiers(t, strings.ReplaceAll(a.body(), "111122223333", ""))

	// Focusing the credential_process profile does not run its command: it
	// may prompt on the terminal Bubble Tea owns. Review: #98 comment
	// 4785342773.
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "proc" {
		a.feed(a.step(key("up")))
	}
	for _, c := range fake.calls {
		if c == "proc" {
			t.Fatalf("focusing the credential_process profile signed in: %v", fake.calls)
		}
	}
	if !strings.Contains(a.view(), "process · ap-southeast-2 · checks when you switch") {
		t.Fatalf("focused credential_process profile lost its note:\n%s", a.view())
	}
	// Moving around and reopening does not sign in again: results are kept
	// for the session.
	n := len(fake.calls)
	a.feed(a.step(key("down")))
	a.feed(a.step(key("up")))
	a.step(key("esc"))
	a.feed(a.step(key("p")))
	if len(fake.calls) != n {
		t.Fatalf("signed in again: %v", fake.calls[n:])
	}
	// r checks every profile again, still not the credential_process one.
	a.feed(a.step(key("r")))
	if len(fake.calls) <= n {
		t.Fatal("r did not check again")
	}
	for _, c := range fake.calls {
		if c == "proc" {
			t.Fatalf("r signed in to the credential_process profile: %v", fake.calls)
		}
	}
	// Enter on it is the only thing that runs it: the switch itself.
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "proc" {
		a.feed(a.step(key("up")))
	}
	cmd := a.step(key("enter"))
	if cmd == nil {
		t.Fatal("Enter did not start the switch")
	}
	if msg, ok := unstamp(cmd()).(profileSwitchedMsg); !ok || msg.profile != "proc" || fake.calls[len(fake.calls)-1] != "proc" {
		t.Fatalf("Enter did not sign in to proc: calls %v", fake.calls)
	}
}

func TestProfileChecksRunAtMostFourAtOnce(t *testing.T) {
	a, _, _ := profileApp(t)
	var mu sync.Mutex
	running, peak := 0, 0
	release := make(chan struct{})
	releaseAll := closer(t, release)
	names := []string{"p1", "p2", "p3", "p4", "p5", "p6", "p7", "work"}
	started := make(chan struct{}, len(names))
	a.app.listProfiles = func() ([]string, error) { return names, nil }
	a.app.newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		mu.Lock()
		running++
		peak = max(peak, running)
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		running--
		mu.Unlock()
		return nil, errors.New("no")
	}
	loaded := a.step(key("p"))()
	resolve := a.step(unstamp(loaded))
	batch, ok := resolve().(tea.BatchMsg)
	if !ok || len(batch) != len(names) {
		t.Fatalf("resolve = %#v", batch)
	}
	var wg sync.WaitGroup
	for _, c := range batch {
		wg.Add(1)
		go func(c tea.Cmd) { defer wg.Done(); c() }(c)
	}
	awaitN(t, started, 4) // four sign-ins hold their slots
	select {
	case <-started:
		t.Fatal("a fifth sign-in started while four were running")
	case <-time.After(20 * time.Millisecond):
	}
	releaseAll()
	wg.Wait()
	if peak != 4 {
		t.Fatalf("peak concurrent sign-ins = %d, want 4", peak)
	}
}

func TestProfileSwitchSwapsTheClientAndResetsTheSession(t *testing.T) {
	a, _, other := profileApp(t)
	old := a.app.access
	if _, ok := old.policyLevel("managed-bucket"); !ok {
		t.Fatal("old session has no policy")
	}
	a.app.buckets.list.cursor = 0
	a.feed(a.step(key("enter"))) // open a bucket in the old session
	// A result from the old client that is still on its way.
	staleOwn := stampCmd(a.app.session, func() tea.Msg {
		return ownAccessMsg{access: awsClient.OwnAccess{Managed: true, Buckets: []model.BucketAccess{{Bucket: "stale", Permission: model.PermRead}}}}
	})
	staleList := stampCmd(a.app.session, func() tea.Msg {
		return bucketsLoadedMsg{buckets: []bucketItem{{name: "stale-bucket"}}, request: uint64(a.app.buckets.listLoad) + 1}
	})

	a.feed(a.step(key("p")))
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "other" {
		a.step(key("up"))
	}
	a.feed(a.step(key("enter")))
	if a.app.client != other || a.app.buckets.client != other || a.app.users.client != other {
		t.Fatal("client not swapped everywhere")
	}
	if a.app.access == old || a.app.buckets.access != a.app.access || a.app.users.record != a.app.access {
		t.Fatal("access record not reset and shared")
	}
	if _, ok := a.app.access.policyLevel("managed-bucket"); ok {
		t.Fatal("old policy carried into the new session")
	}
	if a.app.screen != screenBuckets || a.app.buckets.mode != bucketsList || profilesOf(a.app) != nil {
		t.Fatalf("not back on the bucket list: screen %v mode %v", a.app.screen, a.app.buckets.mode)
	}
	if got := bucketNames(a.app.buckets.items); strings.Join(got, ",") != "listed" {
		t.Fatalf("bucket list not reloaded: %v", got)
	}
	bar := strings.Split(a.view(), "\n")[0]
	if !strings.Contains(bar, "bob · 1 bucket · profile other") {
		t.Fatalf("top bar = %q", bar)
	}

	// Results from the old session are dropped.
	a.feed(staleOwn)
	a.feed(staleList)
	if _, ok := a.app.access.policyLevel("stale"); ok {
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
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "broken" {
		a.step(key("up"))
	}
	profilesOf(a.app).ident["broken"] = profileOutcome{} // not yet resolved as failing
	a.feed(a.step(key("enter")))
	if a.app.client != client || a.app.access != access || profilesOf(a.app) == nil {
		t.Fatal("a failed switch changed the session")
	}
	view := a.view()
	// The sign-in was denied: a permission notice inside the dialog.
	for _, want := range []string{"Not permitted", "Check identity not permitted", "still on the current profile", "╰─ ! details ─"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	assertNoRawIdentifiers(t, strings.ReplaceAll(a.body(), "111122223333", ""))
	a.step(key("!"))
	if shownDetails(a.app) == nil || !strings.Contains(a.view(), "GetCallerIdentity") {
		t.Fatalf("! did not show details:\n%s", a.view())
	}
	a.step(key("esc"))
	a.step(key("esc"))
	if profilesOf(a.app) != nil || a.app.client != client {
		t.Fatal("Esc did not close the dialog")
	}
}

func TestProfileListErrorsStillShowTheCurrentProfile(t *testing.T) {
	a, _, _ := profileApp(t)
	a.app.listProfiles = func() ([]string, error) { return nil, errors.New("permission denied reading config") }
	a.feed(a.step(key("p")))
	if names := profilesOf(a.app).names; len(names) != 1 || names[0] != "work" {
		t.Fatalf("names = %v", names)
	}
	if !strings.Contains(a.view(), "Some profiles could not be read") {
		t.Fatalf("no note:\n%s", a.view())
	}
}

// The "default" row with no [default] section is the environment's
// credentials, which the app started on with an empty profile. It stays
// in the dialog after a switch, and checking or switching back to it
// builds the client the way startup did: with an empty profile, never an
// explicit "default" that the SDK would reject. Integration item D.
func TestUnlistedDefaultResolvesWithAnEmptyProfile(t *testing.T) {
	a, fake, _ := profileApp(t)
	a.app.client.Profile = "default" // started with no profile, no [default] section
	env := &awsClient.Client{S3: newAccessS3(), IAM: selfReadIAM{}, CloudWatch: deniedCloudWatch{}, Region: "us-east-1",
		Account: "777788889999", Profile: "default", CallerARN: "arn:aws:iam::777788889999:user/env-user"}
	fake.clients[""] = env
	fake.errs["default"] = errors.New("failed to get shared config profile, default")
	a.app.listProfiles = func() ([]string, error) { return []string{"other", "work"}, nil }

	a.feed(a.step(key("p")))
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "other" {
		a.feed(a.step(key("down")))
	}
	a.feed(a.step(key("enter")))
	if profileName(a.app.client) != "other" {
		t.Fatalf("did not switch to other: %q", profileName(a.app.client))
	}

	a.feed(a.step(key("p")))
	if profilesOf(a.app).names[0] != "default" {
		t.Fatalf("the environment's default row is gone: %v", profilesOf(a.app).names)
	}
	// r checks it again, as startup built it.
	a.feed(a.step(key("r")))
	if !strings.Contains(a.view(), "env-user") {
		t.Fatalf("the default row was not checked with an empty profile:\n%s", a.view())
	}
	for _, c := range fake.calls {
		if c == "default" {
			t.Fatalf("signed in with an explicit default profile: %v", fake.calls)
		}
	}
	for profilesOf(a.app).names[profilesOf(a.app).cursor] != "default" {
		a.feed(a.step(key("up")))
	}
	cmd := a.step(key("enter"))
	if cmd == nil {
		t.Fatal("Enter did not start the switch")
	}
	if msg, ok := unstamp(cmd()).(profileSwitchedMsg); !ok || msg.err != nil || msg.client != env {
		t.Fatalf("switch back to default: %#v, calls %v", msg, fake.calls)
	}
}

// expiredS3 stands for an active client whose cached credentials have
// expired: any request would make the SDK run the profile's
// credential_process again. It counts the requests the dialog sends.
type expiredS3 struct {
	*accessS3
	mu    sync.Mutex
	lists int
}

func (s *expiredS3) ListBuckets(ctx context.Context, in *s3.ListBucketsInput, opts ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	s.mu.Lock()
	s.lists++
	s.mu.Unlock()
	return s.accessS3.ListBuckets(ctx, in, opts...)
}

// The active profile is a credential_process profile: the dialog never
// sends a request with it (expired credentials would run the command while
// the TUI owns the terminal). It shows what is known and "checks when you
// switch". Review: #111-4.
func TestActiveCredentialProcessProfileIsNotRechecked(t *testing.T) {
	a, _, _ := profileApp(t)
	s := &expiredS3{accessS3: newAccessS3()}
	a.app.client.S3 = s
	a.app.profileInfo = func(_ context.Context, name string) (awsClient.ProfileInfo, error) {
		if name == "work" {
			return awsClient.ProfileInfo{Kind: awsClient.ProfileProcess, Region: "us-east-1", CredentialProcess: true}, nil
		}
		return awsClient.ProfileInfo{}, awsClient.ErrProfileNotFound
	}
	a.feed(a.step(key("p")))
	a.feed(a.step(key("r")))
	if s.lists != 0 {
		t.Fatalf("the dialog sent %d ListBuckets with the active credential_process profile", s.lists)
	}
	// You can't switch to the active profile, so its row doesn't say
	// "checks when you switch". Review: round 3, item 3.
	view := a.view()
	if !strings.Contains(view, "restricted · process · us-east-1 · active, not re-checked here") || strings.Contains(view, "checks when you switch") {
		t.Fatalf("active profile row:\n%s", view)
	}
}

// --no-probe holds for the whole session: the client a profile switch
// builds has probes off too, and the new session sends no probe.
func TestNoProbeSurvivesAProfileSwitch(t *testing.T) {
	a, _, other := profileApp(t)
	a.app.client.DisableProbes()
	a.app = a.app.withNoProbe(true)
	a.feed(a.step(key("p")))
	for d := profilesOf(a.app); d.names[d.cursor] != "other"; d = profilesOf(a.app) {
		a.step(key("up"))
	}
	a.feed(a.step(key("enter")))
	if a.app.client != other {
		t.Fatal("did not switch")
	}
	if other.ProbesEnabled() {
		t.Fatal("the switched-to client has probes on despite --no-probe")
	}
	a.feed(a.app.buckets.checkFolder(bucketItem{name: "listed", region: "eu-west-1"}, "x/", true, "x/report.pdf"))
	if heads, puts, deletes := other.S3.(*accessS3).counts(); heads+puts+deletes != 0 {
		t.Fatalf("probes sent after the switch: %d head, %d put, %d delete", heads, puts, deletes)
	}
}

// A switch stops the old session's checks, sizes the new screens to the
// terminal (so a review opened next fits its path field to it), keeps a
// failure popup open over the dialogs it closes, and says which profile
// is now in use.
func TestSwitchToCarriesSizeAndPopupAndStopsOldChecks(t *testing.T) {
	a := layoutApp(100, 30)
	oldChecks := a.buckets.checks
	openProfileDialog(&a, &profileDialog{names: []string{"dev-profile", "other"}, current: "dev-profile", ident: map[string]profileOutcome{}})
	openFailure(&a, overlayFailure())

	client := &awsClient.Client{Profile: "other", Region: "us-east-1", Account: "000000000000", CallerARN: "arn:aws:iam::000000000000:user/bob"}
	a, _ = a.switchTo(client)

	if oldChecks.ctx.Err() == nil {
		t.Error("the old session's checks were not stopped")
	}
	if a.buckets.checks == oldChecks {
		t.Error("the new session reuses the old checker")
	}
	if a.buckets.width != 100 || a.buckets.height != 29 || a.users.width != 100 || a.users.height != 29 {
		t.Errorf("screens not sized to the terminal: buckets %dx%d, users %dx%d", a.buckets.width, a.buckets.height, a.users.width, a.users.height)
	}
	fitted := newBucketsModel(client)
	fitted.resize(100, 29)
	fitted, _ = fitted.prepareLocalUpload("/home/editor/renders/notes.txt")
	switched, _ := a.buckets.prepareLocalUpload("/home/editor/renders/notes.txt")
	if got, want := reviewPopup(switched).path.Width, reviewPopup(fitted).path.Width; got != want {
		t.Errorf("review path field %d wide after the switch, want %d", got, want)
	}
	if failureOf(a) == nil || profilesOf(a) != nil {
		t.Errorf("after the switch: popup open %v, profile dialog open %v", failureOf(a) != nil, profilesOf(a) != nil)
	}
	step(&a, key("enter")) // dismiss the popup
	if view := ansi.Strip(a.View()); !strings.Contains(view, "Switched to profile other.") {
		t.Errorf("no switch message:\n%s", view)
	}
}

// resize, which the switch and every terminal resize use, refits an open
// review's path field to the new width. The switch itself never has a
// review open (its screens are new), so this is where the refit shows.
func TestResizeRefitsTheReviewPathField(t *testing.T) {
	a := layoutApp(100, 30)
	transferScene(&a, false)
	wide := reviewPopup(a.buckets).path.Width
	step(&a, tea.WindowSizeMsg{Width: 60, Height: 30})
	r := *reviewPopup(a.buckets)
	r.fitPathField(60)
	if got := reviewPopup(a.buckets).path.Width; got == wide || got != r.path.Width {
		t.Fatalf("path field %d wide after resizing from 100 (%d) to 60, want %d", got, wide, r.path.Width)
	}
}

// A profile whose settings can't be read (the config file became
// unreadable after startup) may run a credential_process, so it is treated
// like one: the dialog sends no request for it, not even with the active
// client, and says why. A profile that is not in the files at all runs
// nothing and is still checked. Issue #112 comment.
func TestUnreadableProfileInfoSendsNoRequest(t *testing.T) {
	a, fake, _ := profileApp(t)
	s := &expiredS3{accessS3: newAccessS3()}
	a.app.client.S3 = s
	unreadable := errors.New("open config: permission denied")
	a.app.profileInfo = func(_ context.Context, name string) (awsClient.ProfileInfo, error) {
		switch name {
		case "work", "broken":
			return awsClient.ProfileInfo{}, unreadable
		case "other":
			return awsClient.ProfileInfo{Kind: awsClient.ProfileIAMUser, Region: "eu-west-1"}, nil
		}
		return awsClient.ProfileInfo{}, awsClient.ErrProfileNotFound
	}
	a.feed(a.step(key("p")))
	a.feed(a.step(key("r")))
	if s.lists != 0 {
		t.Fatalf("the dialog sent %d ListBuckets with the active client although its profile is unreadable", s.lists)
	}
	calls := append([]string(nil), fake.calls...)
	sort.Strings(calls)
	if strings.Join(calls, ",") != "default,default,other,other" {
		t.Fatalf("signed in to %v", calls)
	}
	view := a.view()
	for _, want := range []string{"broken    settings unreadable, not checked", "restricted · IAM user · us-east-1 · settings unreadable"} {
		if !strings.Contains(view, want) {
			t.Fatalf("dialog lacks %q:\n%s", want, view)
		}
	}
}
