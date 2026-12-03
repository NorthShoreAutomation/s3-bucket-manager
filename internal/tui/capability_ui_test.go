package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

func TestHintsHideKnownDeniedActionsAndKeepUnknownOnes(t *testing.T) {
	a := layoutApp(100, 30)
	a.access.record("demo-media-archive", "clients/acme/", capDelete, stateDenied, sourceProbe, "")
	a.access.record("demo-media-archive", "clients/acme/", capDownload, stateAllowed, sourceProbe, "")
	hints := lastLine(a.View())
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
	if got := permitted([]gatedHint{hintFor(screenIDFiles, "x")}, a.access, "demo-media-archive", "other/"); len(got) != 1 {
		t.Fatalf("delete hidden in another folder: %v", got)
	}
}

func TestPolicyLevelAloneNeverHidesAHint(t *testing.T) {
	a := layoutApp(160, 30)
	a.access.recordPolicy([]model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermRead}})
	hints := lastLine(a.View())
	for _, want := range []string{"x delete", "u upload", "n folder"} {
		if !strings.Contains(hints, want) {
			t.Fatalf("%q hidden on policy grounds alone: %q", want, hints)
		}
	}
}

func TestCommandsShowThreeStatesAndEnterOnDeniedDoesNotRun(t *testing.T) {
	a := layoutApp(120, 40)
	a.access.record("demo-media-archive", "clients/acme/", capDelete, stateDenied, sourceObserved, "s3:DeleteObject")
	a.access.record("demo-media-archive", "clients/acme/", capDownload, stateAllowed, sourceProbe, "")
	step(&a, key("?"))
	plain := ansi.Strip(a.View())
	for _, want := range []string{"Download", "● x"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("Commands missing %q:\n%s", want, plain)
		}
	}
	for _, row := range [][2]string{{"Upload (this computer or URL)", "unknown"}, {"Share link", "unknown"}, {"Delete focused or selected", "not permitted (s3:Del"}} {
		if !hasRow(plain, row[0], row[1]) {
			t.Fatalf("Commands missing row %q:\n%s", row, plain)
		}
	}
	if hasRow(plain, "Download", "not") {
		t.Fatalf("allowed Download carries a note:\n%s", plain)
	}
	for commandsOf(a).items[commandsOf(a).cursor].label != "Delete focused or selected" {
		step(&a, key("down"))
	}
	step(&a, key("enter"))
	if commandsOf(a) != nil || a.buckets.mode != bucketDetail {
		t.Fatalf("denied action ran: mode %v", a.buckets.mode)
	}
	if !strings.Contains(a.buckets.detailMessage, "Delete focused or selected is not permitted") || !strings.Contains(ansi.Strip(a.View()), "not permitted") {
		t.Fatalf("status = %q", a.buckets.detailMessage)
	}
}

func TestUsersScreensHideDeniedHints(t *testing.T) {
	a := layoutApp(160, 30)
	a.screen = screenUsers
	a.users.list.loading = false
	a.users.list.items = []userItem{{name: "alice"}}
	for _, want := range []string{"c create", "K keys", "x delete", "R refresh policies"} {
		if !strings.Contains(lastLine(a.View()), want) {
			t.Fatalf("missing %q: %q", want, lastLine(a.View()))
		}
	}
	a.access.record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
	a.access.record("", "", capManageKeys, stateDenied, sourceObserved, "iam:ListAccessKeys")
	for _, banned := range []string{"c create", "K keys", "x delete", "R refresh"} {
		if strings.Contains(lastLine(a.View()), banned) {
			t.Fatalf("%q still hinted: %q", banned, lastLine(a.View()))
		}
	}
	setUsersMode(&a.users, usersKeys)
	a.users.detail.user = "alice"
	a.users.keys.known = true
	if hints := lastLine(a.View()); strings.Contains(hints, "c create key") || strings.Contains(hints, "x delete") {
		t.Fatalf("keys hints = %q", hints)
	}
}

func TestShareWarnsWhenDownloadIsDenied(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	if strings.Contains(ansi.Strip(a.View()), shareDeniedWarning[:30]) {
		t.Fatal("warning shown without a known denial")
	}
	a.buckets.popup = nil
	a.access.record("demo-media-archive", "clients/acme/", capDownload, stateDenied, sourceProbe, "")
	step(&a, key("s"))
	if sharePopup(a.buckets) == nil {
		t.Fatal("share did not open")
	}
	// The warning is inside the share popup.
	if plain := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(sharePopup(a.buckets).View(100, 29)), "│", "")), " "); !strings.Contains(plain, "These credentials can't download here, so a link they sign won't work.") {
		t.Fatalf("share dialog has no warning:\n%s", ansi.Strip(a.View()))
	}
}

func TestRefreshPoliciesNeedsREFRESHAndReportsTheCount(t *testing.T) {
	fake := &fakeIAM{users: []string{"alice", "bob"}, policy: rwPolicy}
	m := newUsersModel(&awsClient.Client{IAM: fake})
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}, {name: "bob"}}
	m.width, m.height = 100, 30
	m, _ = m.update(key("R"))
	if usersModeOf(m) != usersRefreshPolicies {
		t.Fatal("R did not open the review")
	}
	if view := strings.Join(strings.Fields(ansi.Strip(m.view())), " "); !strings.Contains(view, "Re-apply current access for 2 managed users") || !strings.Contains(view, "(adds self-read).") || !strings.Contains(view, "Type REFRESH to confirm") {
		t.Fatalf("review:\n%s", view)
	}
	for _, r := range "refresh" {
		m, _ = m.update(key(string(r)))
	}
	var cmd tea.Cmd
	m, cmd = m.update(key("enter"))
	if cmd != nil || m.mutation.running || len(fake.putUsers()) != 0 {
		t.Fatal("refresh ran without typing REFRESH")
	}
	m.confirmField.input.SetValue("REFRESH")
	m, cmd = m.update(key("enter"))
	if cmd == nil {
		t.Fatal("REFRESH did not start the refresh")
	}
	m, _ = m.update(cmd())
	if len(fake.putUsers()) != 2 || usersModeOf(m) != usersList || m.message != "Refreshed s3m policies for 2 managed users." {
		t.Fatalf("put %v, mode %v, message %q", fake.putUsers(), usersModeOf(m), m.message)
	}
}

// On Access, Enter edits what the cursor is on: a user's permission on a
// user row (manage users), public access on the bucket or a folder
// (change public access). The hint is gated by that action, not by the
// first table row whose key reads "Enter".
func TestAccessEnterHintFollowsTheRowsAction(t *testing.T) {
	cases := []struct {
		name      string
		onUser    bool
		denied    capability
		wantEnter bool
	}{
		{"user row, public denied", true, capChangePublic, true},
		{"user row, users denied", true, capManageUsers, false},
		{"bucket row, users denied", false, capManageUsers, true},
		{"bucket row, public denied", false, capChangePublic, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			accessReadableScene(&a)
			if c.onUser {
				for range 3 { // past the bucket and both folders to the first user
					step(&a, key("j"))
				}
			}
			a.access.record("demo-media-archive", "", c.denied, stateDenied, sourceProbe, "")
			hints := lastLine(a.View())
			if got := strings.Contains(hints, "Enter edit"); got != c.wantEnter {
				t.Fatalf("Enter edit hinted = %v, want %v: %q", got, c.wantEnter, hints)
			}
			// The ? panel lists the same edit for this row, permitted the
			// same way.
			step(&a, key("?"))
			if commandsOf(a) == nil {
				t.Fatal("? did not open the commands")
			}
			edits := 0
			for i, act := range commandsOf(a).items {
				if act.press != "e" {
					continue
				}
				edits++
				if allowed := commandsOf(a).statusAt(i).state != stateDenied; allowed != c.wantEnter {
					t.Errorf("? lists %q allowed = %v, want %v", act.label, allowed, c.wantEnter)
				}
			}
			if edits != 1 {
				t.Errorf("? lists %d edit rows, want 1", edits)
			}
		})
	}
}

// With public-access changes denied and user management allowed, a user
// row's edit is still offered and runs, from the keyboard and from ?.
// Review: #98 comment 4785342767.
func TestAccessUserRowEditRunsWhenPublicChangesAreDenied(t *testing.T) {
	for _, viaPanel := range []bool{false, true} {
		a := layoutApp(100, 30)
		accessReadableScene(&a)
		for range 3 { // past the bucket and both folders to the first user
			step(&a, key("j"))
		}
		a.access.record("demo-media-archive", "", capChangePublic, stateDenied, sourceProbe, "")
		a.access.record("", "", capManageUsers, stateAllowed, sourceProbe, "")
		if hints := lastLine(a.View()); !strings.Contains(hints, "Enter edit") {
			t.Fatalf("Enter edit not hinted on a user row: %q", hints)
		}
		if viaPanel {
			step(&a, key("?"))
			if commandsOf(a) == nil {
				t.Fatal("? did not open the commands")
			}
			found := false
			for i, act := range commandsOf(a).items {
				if act.press == "e" {
					found = act.label == "Edit user access" && commandsOf(a).statusAt(i).state == stateAllowed
					commandsOf(a).cursor = i
				}
			}
			if !found {
				t.Fatal("? does not offer Edit user access as allowed")
			}
		}
		step(&a, key("enter"))
		if commandsOf(a) != nil || a.buckets.mode != bucketDetailPickPerm || a.buckets.assign.user != "demo-uploader" {
			t.Fatalf("via panel %v: mode %d, user %q, panel open %v", viaPanel, a.buckets.mode, a.buckets.assign.user, commandsOf(a) != nil)
		}
	}
}

// The selection border hints delete like the plain Files border: hidden
// where deleting is known denied.
func TestSelectionHintsFollowDeletePermission(t *testing.T) {
	a := sceneApp(t, "files-marked", 100, 30)
	if last := lastLine(a.View()); !strings.Contains(last, "x delete selected") {
		t.Fatalf("no delete hint for the selection: %q", last)
	}
	a.access.record("demo-media-archive", "clients/acme/", capDelete, stateDenied, sourceProbe, "")
	last := lastLine(a.View())
	if strings.Contains(last, "x delete selected") {
		t.Fatalf("selection offers delete where it is denied: %q", last)
	}
	if !strings.Contains(last, "3 selected") || !strings.Contains(last, "Esc clear") {
		t.Fatalf("selection hints lost the count or clear: %q", last)
	}
}

// runRefresh types REFRESH on the users list and delivers the result.
func runRefresh(t *testing.T, fake *fakeIAM) usersModel {
	t.Helper()
	return runRefreshAt(t, fake, 160, 30)
}

// runRefreshAt is runRefresh on a width x height screen.
func runRefreshAt(t *testing.T, fake *fakeIAM, width, height int) usersModel {
	t.Helper()
	m := newUsersModel(&awsClient.Client{IAM: fake})
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}, {name: "bob"}}
	m.width, m.height = width, height
	m, _ = m.update(key("R"))
	m.confirmField.input.SetValue("REFRESH")
	m, cmd := m.update(key("enter"))
	if cmd == nil {
		t.Fatal("REFRESH did not start the refresh")
	}
	m, _ = m.update(cmd())
	return m
}

// A refresh that skipped a user says what the refresh reported, once:
// no "then stopped" and no second count. Integration item A.
func TestRefreshReportsSkippedUsersOnce(t *testing.T) {
	fake := &fakeIAM{users: []string{"alice", "bob"}, policy: rwPolicy, putUser: func(user string) error {
		if user == "bob" {
			return awstest.Denied("IAM", "PutUserPolicy", "iam:PutUserPolicy")
		}
		return nil
	}}
	m := runRefresh(t, fake)
	line := shownLine(m.errs.get(errUserAction))
	if !strings.Contains(line, `skipped 1 user ("bob") and updated 1`) || strings.Contains(line, "then stopped") || strings.Contains(line, "Refreshed 1 user") {
		t.Fatalf("refresh line: %q", line)
	}
}

// Users whose rewritten policy left out self-read are named with the note.
// Integration item A.
func TestRefreshNamesUsersWithoutSelfRead(t *testing.T) {
	tries := map[string]int{}
	fake := &fakeIAM{users: []string{"alice", "bob"}, policy: rwPolicy, putUser: func(user string) error {
		tries[user]++
		if user == "alice" && tries[user] == 1 {
			return awstest.APIErr("IAM", "PutUserPolicy", "LimitExceeded", "Maximum policy size exceeded")
		}
		return nil
	}}
	m := runRefresh(t, fake)
	// The status line and the note box both show: the note is boxed under
	// the list, whole, since a status line would cut it.
	view := m.view()
	assertOnScreen(t, view, "Refreshed s3m policies for 2 managed users.")
	assertNoteShown(t, view, `"alice"`)
}

// assertOnScreen checks that the rendered view holds want on one line.
func assertOnScreen(t *testing.T, view, want string) {
	t.Helper()
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, want) {
			return
		}
	}
	t.Fatalf("%q is not on screen:\n%s", want, ansi.Strip(view))
}

// assertNoteShown checks that view holds the self-read note in full,
// naming want.
func assertNoteShown(t *testing.T, view, want string) {
	t.Helper()
	flat := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(view), "│", " ")), " ")
	for _, s := range []string{want, awsClient.SelfReadOmittedNote} {
		if !strings.Contains(flat, s) {
			t.Fatalf("missing %q:\n%s", s, ansi.Strip(view))
		}
	}
}

// A cancelled refresh says honestly how many were updated first.
// Integration item A.
func TestCancelledRefreshSaysHowManyWereUpdated(t *testing.T) {
	m := newUsersModel(&awsClient.Client{IAM: &fakeIAM{}})
	m.list.loading = false
	m.width, m.height = 160, 30
	_, id := m.mutation.start()
	m.mutation.cancelling = true
	m, _ = m.update(usersResultMsg{id: id, kind: resultRefresh, count: 3, err: fmt.Errorf("refresh cancelled after 3 updated: %w", context.Canceled)})
	if line := shownLine(m.errs.get(errUserAction)); !strings.Contains(line, "Refresh cancelled after updating 3 users.") {
		t.Fatalf("cancel line: %q", line)
	}
}

// When the refresh error is a denial, its notice still carries the
// self-read note. Integration item A.
func TestRefreshDenialNoticeKeepsTheSelfReadNote(t *testing.T) {
	tries := 0
	fake := &fakeIAM{users: []string{"alice", "bob"}, policy: rwPolicy, putUser: func(user string) error {
		if user == "bob" {
			return awstest.Denied("IAM", "PutUserPolicy", "iam:PutUserPolicy")
		}
		tries++
		if tries == 1 {
			return awstest.APIErr("IAM", "PutUserPolicy", "LimitExceeded", "Maximum policy size exceeded")
		}
		return nil
	}}
	m := runRefresh(t, fake)
	view := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.view()), "│", " ")), " ")
	for _, want := range []string{`skipped 1 user ("bob") and updated 1`, `Self-read left out for "alice"`} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
}

// A cancelled refresh also names the users it skipped before the cancel.
func TestCancelledRefreshNamesSkippedUsers(t *testing.T) {
	m := newUsersModel(&awsClient.Client{IAM: &fakeIAM{}})
	m.list.loading = false
	m.width, m.height = 160, 30
	_, id := m.mutation.start()
	m.mutation.cancelling = true
	m, _ = m.update(usersResultMsg{id: id, kind: resultRefresh, count: 3, skipped: []string{"bob"}, err: fmt.Errorf("refresh cancelled after 3 updated, with 1 user skipped (\"bob\"): %w", context.Canceled)})
	if line := shownLine(m.errs.get(errUserAction)); !strings.Contains(line, `Refresh cancelled after updating 3 users, with 1 skipped ("bob").`) {
		t.Fatalf("cancel line: %q", line)
	}
}

// Before the policy is known, the Access border offers Enter to edit public
// access, as the ? panel does with the access unknown; Enter then asks for
// a refresh. Once the policy is known unreadable, or the change denied,
// neither offers it as runnable.
func TestPublicAccessEditOfferedWhilePolicyUnknown(t *testing.T) {
	editRow := func(a App) (actionStatus, bool) {
		step(&a, key("?"))
		c := commandsOf(a)
		if c == nil {
			t.Fatal("? did not open the commands")
		}
		for i, act := range c.items {
			if act.press == "e" {
				return c.statusAt(i), true
			}
		}
		return actionStatus{}, false
	}

	a := layoutApp(100, 30)
	a.buckets.open.policyNote = "" // the policy read has not come back
	step(&a, key("tab"))
	if a.buckets.cursorRowKind() != policyRow || openItem(&a.buckets).policyKnown {
		t.Fatal("not on the bucket row with the policy unknown")
	}
	if hints := lastLine(a.View()); !strings.Contains(hints, "Enter edit") {
		t.Fatalf("border hides the edit while the policy is unknown: %q", hints)
	}
	if st, ok := editRow(a); !ok || st.state != stateUnknown {
		t.Fatalf("? lists the edit as %+v (listed %v), want unknown", st, ok)
	}
	step(&a, key("e"))
	if view := ansi.Strip(a.View()); !strings.Contains(view, "refresh Access before editing") {
		t.Fatalf("Enter on an unknown policy did not ask for a refresh:\n%s", view)
	}

	// The policy is known unreadable.
	a = layoutApp(100, 30)
	step(&a, key("tab"))
	if hints := lastLine(a.View()); strings.Contains(hints, "Enter edit") {
		t.Fatalf("border offers the edit with the policy unreadable: %q", hints)
	}

	// The change is known denied.
	a = layoutApp(100, 30)
	a.buckets.open.policyNote = ""
	a.access.record("demo-media-archive", "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	step(&a, key("tab"))
	if hints := lastLine(a.View()); strings.Contains(hints, "Enter edit") {
		t.Fatalf("border offers a denied edit: %q", hints)
	}
	if st, _ := editRow(a); st.state != stateDenied {
		t.Fatalf("? lists the denied edit as %+v", st)
	}
}

// A denied folder listing on Access hides the public-access edit, as the
// screen explains the denial in its place; and where the policy is known
// unreadable, Enter says so instead of asking for a refresh that can't
// help.
func TestPublicAccessEditWhenAccessIsUnreadable(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("tab"))
	step(&a, bucketErrorMsg{err: awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"), kind: errPrefixes, bucket: "demo-media-archive", request: a.buckets.open.prefixLoad.next()})
	if a.buckets.open.policyNote != "" || !isDenial(a.buckets.errs.get(errPrefixes)) {
		t.Fatal("not in the denied-listing state")
	}
	if hints := lastLine(a.View()); strings.Contains(hints, "Enter edit") {
		t.Fatalf("border offers the edit beside a denied listing: %q", hints)
	}

	a = layoutApp(100, 30)
	step(&a, key("tab"))
	step(&a, key("e"))
	view := ansi.Strip(a.View())
	if strings.Contains(view, "refresh Access") || !strings.Contains(view, "isn't readable with these credentials") {
		t.Fatalf("Enter on an unreadable policy:\n%s", view)
	}
}
