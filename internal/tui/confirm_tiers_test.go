package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// typeInto types text into a model's confirmation through its keys.
func typeConfirm[M any](m M, text string, update func(M, tea.KeyMsg) (M, tea.Cmd)) M {
	for _, r := range text {
		m, _ = update(m, key(string(r)))
	}
	return m
}

func bucketsUpdate(m bucketsModel, k tea.KeyMsg) (bucketsModel, tea.Cmd) { return m.update(k) }

// filesModel is a bucket open on a folder with one file and one folder.
func filesModel(file string) bucketsModel {
	m := newBucketsModel(&awsClient.Client{})
	m.loading = false
	setBuckets(&m, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
	openListed(&m)
	m.files.prefix = "docs/"
	setBrowse(&m, []awsClient.BrowseItem{{Name: file, Key: "docs/" + file}, {Name: "old/", Key: "docs/old/", IsFolder: true}}...)
	return m
}

func TestDeletingAFileNeedsItsExactName(t *testing.T) {
	m, _ := filesModel("Report.pdf").update(key("x"))
	if m.mode != bucketDetailConfirm {
		t.Fatalf("x did not open the confirmation: mode %v", m.mode)
	}
	view := ansi.Strip(m.view())
	for _, want := range []string{"Delete file", "Type Report.pdf to confirm:", "Enter delete", "Esc cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("dialog missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Apply") {
		t.Fatalf("the button must name the action:\n%s", view)
	}
	for _, typed := range []string{"", "y", "yes", "report.pdf", "Report"} {
		attempt := m
		attempt.confirm.field.input.SetValue(typed)
		attempt, cmd := attempt.update(key("enter"))
		if cmd != nil || attempt.mode != bucketDetailConfirm || attempt.mutation.running {
			t.Fatalf("%q deleted the file", typed)
		}
		if typed != "" && !strings.Contains(ansi.Strip(attempt.view()), "Type Report.pdf exactly") {
			t.Fatalf("a wrong name is not explained:\n%s", ansi.Strip(attempt.view()))
		}
	}
	m = typeConfirm(m, "Report.pdf", bucketsUpdate)
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("the exact name did not delete")
	}
	m, _ = m.update(key("esc"))
	if m.mode != bucketDetail {
		t.Fatal("Esc did not cancel")
	}
}

func TestAHostileNameCanBeTypedAsShown(t *testing.T) {
	m, _ := filesModel("evil\x1b[2J.txt").update(key("x"))
	shown := clean("evil\x1b[2J.txt")
	if !strings.Contains(ansi.Strip(m.view()), "Type "+shown) {
		t.Fatalf("the name to type is not shown escaped:\n%s", ansi.Strip(m.view()))
	}
	m.confirm.field.input.SetValue(shown)
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("the name as shown did not confirm")
	}
}

func TestDeletingAFolderOrSelectionNeedsItsName(t *testing.T) {
	m := filesModel("a.txt")
	m.askDeleteFolder(folderDeletePlan{bucket: m.items[0], key: "docs/old/"})
	for _, typed := range []string{"delete", "y", "Old", "old/"} {
		m.confirm.field.input.SetValue(typed)
		if _, cmd := m.update(key("enter")); cmd != nil {
			t.Fatalf("%q deleted the folder", typed)
		}
	}
	if view := ansi.Strip(m.view()); !strings.Contains(view, "Type old to confirm:") || !strings.Contains(view, "Enter delete folder") {
		t.Fatalf("folder dialog:\n%s", view)
	}
	m.confirm.field.input.SetValue("old")
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("the folder name did not delete")
	}

	s := filesModel("a.txt")
	s.files.selected = map[string]bool{"docs/a.txt": true, "docs/old/": true}
	s, _ = s.update(key("x"))
	if s.mode != bucketDetailDeleteSelection || !strings.Contains(ansi.Strip(s.view()), "Type delete 2 items to confirm:") {
		t.Fatalf("selection dialog:\n%s", ansi.Strip(s.view()))
	}
	for _, typed := range []string{"delete", "Delete 2 items", "delete 1 items"} {
		s.confirm.field.input.SetValue(typed)
		if _, cmd := s.update(key("enter")); cmd != nil {
			t.Fatalf("%q deleted the selection", typed)
		}
	}
	s.confirm.field.input.SetValue("delete 2 items")
	if _, cmd := s.update(key("enter")); cmd == nil {
		t.Fatal("delete 2 items did not delete")
	}
}

// One selected item reads "delete 1 item", in the prompt and in what must
// be typed. Review: #101 comment 4785344383.
func TestDeletingOneSelectedItemUsesTheSingular(t *testing.T) {
	s := filesModel("a.txt")
	s.files.selected = map[string]bool{"docs/a.txt": true}
	s, _ = s.update(key("x"))
	view := ansi.Strip(s.view())
	if s.mode != bucketDetailDeleteSelection || !strings.Contains(view, "Type delete 1 item to confirm:") {
		t.Fatalf("selection dialog:\n%s", view)
	}
	s.confirm.field.input.SetValue("delete 1 items")
	if _, cmd := s.update(key("enter")); cmd != nil {
		t.Fatal("delete 1 items deleted the selection")
	}
	s.confirm.field.input.SetValue("delete 1 item")
	if _, cmd := s.update(key("enter")); cmd == nil {
		t.Fatal("delete 1 item did not delete")
	}
}

func TestDeletingABucketNeedsItsName(t *testing.T) {
	m := newBucketsModel(&awsClient.Client{})
	m.loading = false
	setBuckets(&m, []bucketItem{{name: "media-archive", region: "us-west-2"}}...)
	m, _ = m.update(key("x"))
	for _, typed := range []string{"y", "yes", "Media-Archive"} {
		m.confirm.field.input.SetValue(typed)
		if next, cmd := m.update(key("enter")); cmd != nil || next.mode != bucketsConfirmDeleteNonEmpty {
			t.Fatalf("%q deleted the bucket", typed)
		}
	}
	if view := ansi.Strip(m.view()); !strings.Contains(view, "Enter delete bucket") {
		t.Fatalf("bucket dialog:\n%s", view)
	}
	m.confirm.field.input.SetValue("media-archive")
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("the bucket name did not delete")
	}
}

func TestRemovingAccessAndPublicChangesNeedYes(t *testing.T) {
	// Remove a user's access from the bucket Access tab: y used to do it.
	m := filesModel("a.txt")
	goToTab(&m, 1)
	m.open.users = []bucketUserItem{{"alice", model.PermRead}}
	m.open.accessCursor = 1
	m, _ = m.update(key("x"))
	if m.mode != bucketDetailConfirmRemoveUser {
		t.Fatalf("x did not open the confirmation: %v", m.mode)
	}
	if next, cmd := m.update(key("y")); cmd != nil && next.mutation.running || next.mode != bucketDetailConfirmRemoveUser {
		t.Fatal("y removed access")
	}
	if view := ansi.Strip(m.view()); !strings.Contains(view, "Type yes to confirm:") || !strings.Contains(view, "Enter remove access") {
		t.Fatalf("remove dialog:\n%s", view)
	}
	m.confirm.field.input.SetValue("YES")
	if next, cmd := m.update(key("enter")); cmd == nil || !next.mutation.running {
		t.Fatal("YES did not remove access")
	}

	// Make public.
	p := filesModel("a.txt")
	goToTab(&p, 1)
	openItem(&p).policyKnown = true
	p, _ = p.update(key("enter"))
	if p.mode != bucketDetailConfirm || !strings.Contains(ansi.Strip(p.view()), "Enter make public") {
		t.Fatalf("public dialog:\n%s", ansi.Strip(p.view()))
	}
	if _, cmd := p.update(key("enter")); cmd != nil {
		t.Fatal("Enter alone made the bucket public")
	}
	p.confirm.field.input.SetValue(" yes ")
	if _, cmd := p.update(key("enter")); cmd == nil {
		t.Fatal("yes did not confirm")
	}
}

func TestUserConfirmationTiers(t *testing.T) {
	// Delete a user: the name, not y.
	m := newUsersModel(&awsClient.Client{})
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}}
	m, _ = m.update(key("x"))
	if next, _ := m.update(key("y")); next.mutation.running || usersModeOf(next) != usersConfirmDelete {
		t.Fatal("y deleted the user")
	}
	m.confirmField.input.SetValue("Alice")
	if _, cmd := m.update(key("enter")); cmd != nil {
		t.Fatal("the name is case-sensitive")
	}
	if view := ansi.Strip(m.view()); !strings.Contains(view, "Type alice to confirm:") || !strings.Contains(view, "Enter delete user") {
		t.Fatalf("user dialog:\n%s", view)
	}
	m.confirmField.input.SetValue("alice")
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("the user name did not delete")
	}

	keys := func(status string) usersModel {
		k := newUsersModel(&awsClient.Client{})
		setUsersMode(&k, usersKeys)
		k.detail.user = "alice"
		k.keys.known = true
		k.keys.items = []model.AccessKey{{AccessKeyID: "AKIAEXAMPLE0001", Status: status}}
		k, _ = k.update(key("t"))
		return k
	}
	// Deactivate: yes.
	d := keys("Active")
	if _, cmd := d.update(key("enter")); cmd != nil {
		t.Fatal("Enter alone deactivated a key")
	}
	if !strings.Contains(ansi.Strip(d.view()), "Enter deactivate key") {
		t.Fatalf("deactivate dialog:\n%s", ansi.Strip(d.view()))
	}
	d.confirmField.input.SetValue("yes")
	if _, cmd := d.update(key("enter")); cmd == nil {
		t.Fatal("yes did not deactivate")
	}
	// Activate: a review and Enter.
	a := keys("Inactive")
	if !strings.Contains(ansi.Strip(a.view()), "Enter activate key") {
		t.Fatalf("activate dialog:\n%s", ansi.Strip(a.view()))
	}
	if _, cmd := a.update(key("enter")); cmd == nil {
		t.Fatal("Enter did not activate")
	}
}

func TestGrantingIsAReviewAndChangingNeedsYes(t *testing.T) {
	m := newUsersModel(&awsClient.Client{})
	setUsersMode(&m, usersDetailReview)
	m.detail.user = "alice"
	editUsersDraft(&m, func(d *usersDraft) { d.action, d.bucket, d.permission = editAdd, "files", model.PermRead })
	if !strings.Contains(ansi.Strip(m.view()), "Enter grant access") {
		t.Fatalf("grant dialog:\n%s", ansi.Strip(m.view()))
	}
	if _, cmd := m.update(key("enter")); cmd == nil {
		t.Fatal("Enter did not grant")
	}
	editUsersDraft(&m, func(d *usersDraft) { d.action, d.old = editChange, model.PermReadWrite })
	if _, cmd := m.update(key("enter")); cmd != nil {
		t.Fatal("Enter alone changed a grant")
	}
}
