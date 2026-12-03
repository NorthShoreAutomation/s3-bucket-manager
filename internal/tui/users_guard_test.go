package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// guardUsers is a users model sized to draw, with alice and bob listed.
func guardUsers() usersModel {
	m := newUsersModel(&awsClient.Client{})
	m.width, m.height = 100, 30
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}, {name: "bob"}}
	return m
}

// The New user wizard's bucket step waits only for its own bucket list,
// not for an open user's access.
func TestWizardBucketStepIgnoresDetailLoading(t *testing.T) {
	m := guardUsers()
	setUsersMode(&m, usersCreateBuckets)
	setPickerBuckets(&m, bucketItem{name: "example-bucket"})
	m.detail.loading = true
	view := ansi.Strip(m.view())
	if strings.Contains(view, "Loading buckets") || !strings.Contains(view, "example-bucket") {
		t.Fatalf("wizard waited on the detail's access:\n%s", view)
	}
}

// openAliceAddAccess presses a on alice and lets her access load, which
// opens Add bucket access.
func openAliceAddAccess(t *testing.T) usersModel {
	t.Helper()
	m := guardUsers()
	m, _ = m.update(key("a"))
	m, cmd := m.update(usersResultMsg{id: uint64(m.detail.load), kind: resultAccess, username: "alice"})
	if cmd == nil || usersModeOf(m) != usersDetailPickBucket {
		t.Fatalf("a on alice did not open Add bucket access: mode %v", usersModeOf(m))
	}
	return m
}

// A bucket list that failed in Add bucket access is not shown in the next
// New user wizard.
func TestPickerErrorClearsWhenAPickerOpens(t *testing.T) {
	m := openAliceAddAccess(t)
	m, _ = m.update(usersResultMsg{id: pickerRequest(m), kind: resultBuckets, username: "alice", err: errors.New("bucket list boom")})
	if !strings.Contains(ansi.Strip(m.view()), "bucket list boom") {
		t.Fatalf("the failure is not shown:\n%s", ansi.Strip(m.view()))
	}
	for _, k := range []string{"esc", "esc", "c", "bob", "enter"} {
		m, _ = m.update(key(k))
	}
	if usersModeOf(m) != usersCreateBuckets {
		t.Fatalf("not on the wizard's bucket step: mode %v", usersModeOf(m))
	}
	if view := ansi.Strip(m.view()); strings.Contains(view, "bucket list boom") {
		t.Fatalf("the wizard shows Add bucket access's failure:\n%s", view)
	}
	// Add bucket access starts clean too.
	m.errs.set(errUserPicker, errors.New("bucket list boom"))
	m.detail.user = "alice"
	m.addAccess()
	if m.errs.get(errUserPicker) != nil {
		t.Fatal("Add bucket access kept an earlier picker's failure")
	}
}

// a on alice, Esc before her access loads, then bob's keys, Esc and r:
// bob's access loading does not open Add bucket access.
func TestAddAccessRequestDoesNotOutliveItsUser(t *testing.T) {
	m := guardUsers()
	m, _ = m.update(key("a"))
	for _, k := range []string{"esc", "down", "K", "esc", "r"} {
		m, _ = m.update(key(k))
	}
	if m.detail.user != "bob" || usersModeOf(m) != usersDetail {
		t.Fatalf("not on bob's access: user %q mode %v", m.detail.user, usersModeOf(m))
	}
	m, _ = m.update(usersResultMsg{id: uint64(m.detail.load), kind: resultAccess, username: "bob"})
	if m.popup != nil {
		t.Fatalf("bob's access opened %T unasked", m.popup)
	}
}

// Buckets that arrive after the wizard went back to the name step are
// dropped; the bucket step loads afresh when it opens again.
func TestWizardDropsBucketsAfterLeavingTheBucketStep(t *testing.T) {
	m := guardUsers()
	for _, k := range []string{"c", "bob", "enter"} {
		m, _ = m.update(key(k))
	}
	if usersModeOf(m) != usersCreateBuckets {
		t.Fatalf("not on the bucket step: mode %v", usersModeOf(m))
	}
	id := pickerRequest(m)
	m, _ = m.update(key("esc"))
	m, _ = m.update(usersResultMsg{id: id, kind: resultBuckets, buckets: []bucketItem{{name: "example-bucket"}}, err: errors.New("bucket list boom")})
	if usersModeOf(m) != usersCreate || !pickerBusy(m) || len(pickerBuckets(m)) != 0 || m.errs.get(errUserPicker) != nil {
		t.Fatalf("buckets applied on the name step: mode %v %s", usersModeOf(m), usersState(m))
	}
}

// Access that loads while a dialog is open, or while the keys page is
// showing, does not open Add bucket access over it.
func TestAddAccessWaitsForTheAccessPage(t *testing.T) {
	for _, c := range []struct {
		name      string
		elsewhere func(m *usersModel)
	}{
		{"dialog", func(m *usersModel) { m.popup = refreshPolicies{} }},
		{"keys", func(m *usersModel) { m.mode = usersKeys }},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := guardUsers()
			m, _ = m.update(key("a"))
			c.elsewhere(&m)
			before := usersModeOf(m)
			m, _ = m.update(usersResultMsg{id: uint64(m.detail.load), kind: resultAccess, username: "alice"})
			if usersModeOf(m) != before || m.detail.assignAfterLoad {
				t.Fatalf("access opened Add bucket access: mode %v, was %v", usersModeOf(m), before)
			}
		})
	}
}

// The credentials screen has no Commands panel of its own.
func TestCredentialsScreenHasNoScreenID(t *testing.T) {
	m := guardUsers()
	m.mode = usersShowCreds
	if id := m.screenID(); id != screenNone {
		t.Fatalf("credentials screen ID %v", id)
	}
}
