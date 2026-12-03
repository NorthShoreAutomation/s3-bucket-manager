package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestListMoveWrapsAndClamps(t *testing.T) {
	cases := []struct {
		key                       string
		cursor, count, page, want int
		ok                        bool
	}{
		// No rows or one row: movement keys do nothing.
		{"up", 0, 0, 5, 0, true}, {"down", 0, 0, 5, 0, true}, {"end", 0, 0, 5, 0, true},
		{"up", 0, 1, 5, 0, true}, {"down", 0, 1, 5, 0, true}, {"pgdown", 0, 1, 5, 0, true},
		// Two rows: up and down wrap.
		{"up", 0, 2, 5, 1, true}, {"down", 1, 2, 5, 0, true}, {"down", 0, 2, 5, 1, true},
		// Many rows.
		{"up", 0, 10, 3, 9, true}, {"down", 9, 10, 3, 0, true}, {"up", 5, 10, 3, 4, true},
		{"k", 0, 10, 3, 9, true}, {"j", 9, 10, 3, 0, true},
		// PgUp/PgDn clamp at the ends; they never wrap.
		{"pgup", 1, 10, 3, 0, true}, {"pgup", 0, 10, 3, 0, true}, {"pgdown", 8, 10, 3, 9, true}, {"pgdown", 9, 10, 3, 9, true},
		{"pgdown", 2, 10, 3, 5, true},
		// Home and End jump.
		{"home", 7, 10, 3, 0, true}, {"end", 2, 10, 3, 9, true},
		// Anything else is not navigation.
		{"x", 4, 10, 3, 4, false}, {"enter", 4, 10, 3, 4, false},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s-%d-of-%d", c.key, c.cursor, c.count), func(t *testing.T) {
			got, ok := listMove(c.key, c.cursor, c.count, c.page, true)
			if got != c.want || ok != c.ok {
				t.Fatalf("listMove(%q, %d, %d, %d) = %d, %v; want %d, %v", c.key, c.cursor, c.count, c.page, got, ok, c.want, c.ok)
			}
		})
	}
	if _, ok := listMove("k", 3, 10, 3, false); ok {
		t.Fatal("k moved without vim keys")
	}
}

// manyFiles fills the Files list with n files.
func manyFiles(a *App, n int) {
	var files []awsClient.BrowseItem
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("file-%02d.txt", i)
		files = append(files, awsClient.BrowseItem{Name: name, Key: "clients/acme/" + name, Size: 1})
	}
	setBrowse(&a.buckets, files...)
	a.buckets.files.list.cursor, a.buckets.files.list.offset = 0, 0
}

func TestFilesViewportFollowsTheWrap(t *testing.T) {
	a := layoutApp(100, 20)
	manyFiles(&a, 40)
	step(&a, key("up"))
	if a.buckets.files.list.cursor != 39 {
		t.Fatalf("up on the first row went to %d", a.buckets.files.list.cursor)
	}
	if !strings.Contains(ansi.Strip(a.View()), "file-39.txt") {
		t.Fatalf("last row not visible after the wrap:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("j"))
	if a.buckets.files.list.cursor != 0 || a.buckets.files.list.offset != 0 || !strings.Contains(ansi.Strip(a.View()), "file-00.txt") {
		t.Fatalf("down on the last row: cursor %d offset %d", a.buckets.files.list.cursor, a.buckets.files.list.offset)
	}
	step(&a, key("end"))
	if a.buckets.files.list.cursor != 39 {
		t.Fatalf("End went to %d", a.buckets.files.list.cursor)
	}
	step(&a, key("pgdown"))
	if a.buckets.files.list.cursor != 39 {
		t.Fatalf("PgDn at the end wrapped to %d", a.buckets.files.list.cursor)
	}
	step(&a, key("home"))
	step(&a, key("pgup"))
	if a.buckets.files.list.cursor != 0 {
		t.Fatalf("PgUp at the top wrapped to %d", a.buckets.files.list.cursor)
	}
}

func TestWrapStaysWithinFilteredResults(t *testing.T) {
	a := layoutApp(100, 20)
	manyFiles(&a, 40)
	step(&a, key("/"))
	typeText(&a, "-3")
	if len(a.buckets.files.items) != 10 {
		t.Fatalf("filter kept %d files", len(a.buckets.files.items))
	}
	// j and k are typed into the filter, not used to move.
	step(&a, key("j"))
	if !strings.HasSuffix(a.buckets.filterInput.Value(), "j") {
		t.Fatalf("j not typed into the filter: %q", a.buckets.filterInput.Value())
	}
	step(&a, key("backspace"))
	step(&a, key("enter"))
	step(&a, key("k"))
	if a.buckets.files.list.cursor != 9 || a.buckets.files.items[9].Name != "file-39.txt" {
		t.Fatalf("up wrapped to %d", a.buckets.files.list.cursor)
	}
	step(&a, key("down"))
	if a.buckets.files.list.cursor != 0 {
		t.Fatalf("down wrapped to %d", a.buckets.files.list.cursor)
	}
}

func TestVimKeysTypeIntoTextFields(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("n"))
	typeText(&a, "jkhl")
	if got := a.buckets.prefixInput.Value(); got != "jkhl" {
		t.Fatalf("new folder name = %q", got)
	}
	u := newUsersModel(nil)
	u.list.loading = false
	u.list.items = []userItem{{name: "alice"}}
	u, _ = u.update(key("/"))
	for _, r := range "jkhl" {
		u, _ = u.update(key(string(r)))
	}
	if u.list.filter.query != "jkhl" || usersModeOf(u) != usersList {
		t.Fatalf("users filter = %q, mode %v", u.list.filter.query, usersModeOf(u))
	}
}

func TestVimKeysMoveOpenAndGoBack(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.files.list.cursor = 0 // archive/
	step(&a, key("l"))
	if a.buckets.files.prefix != "clients/acme/archive/" {
		t.Fatalf("l did not open the folder: %q", a.buckets.files.prefix)
	}
	step(&a, browseLoadedMsg{bucket: "demo-media-archive", prefix: "clients/acme/archive/", items: []awsClient.BrowseItem{{Name: "a.txt", Key: "clients/acme/archive/a.txt"}}, request: uint64(a.buckets.files.load)})
	step(&a, key("h"))
	if a.buckets.files.prefix != "clients/acme/" {
		t.Fatalf("h did not go back: %q", a.buckets.files.prefix)
	}

	// Bucket list: k wraps, l opens.
	b := layoutApp(100, 30)
	b.screen = screenBuckets
	b.buckets.mode = bucketsList
	setBuckets(&b.buckets, append(b.buckets.items, bucketItem{name: "second", region: "us-west-2"})...)
	b.buckets.list.cursor = 0
	step(&b, key("k"))
	if b.buckets.list.cursor != 1 {
		t.Fatalf("k on the first bucket went to %d", b.buckets.list.cursor)
	}
	step(&b, key("l"))
	if b.buckets.mode != bucketDetail || b.buckets.currentBucketName() != "second" {
		t.Fatal("l did not open the bucket")
	}

	// Users list, user access and keys.
	u := newUsersModel(nil)
	u.list.loading = false
	u.list.items = []userItem{{name: "alice"}, {name: "bob"}}
	u, _ = u.update(key("k"))
	if u.list.cursor != 1 {
		t.Fatalf("k wrapped to %d", u.list.cursor)
	}
	u, _ = u.update(key("j"))
	if u.list.cursor != 0 {
		t.Fatalf("j wrapped to %d", u.list.cursor)
	}
	u, _ = u.update(key("l"))
	if usersModeOf(u) != usersDetail || u.detail.user != "alice" {
		t.Fatal("l did not open the user")
	}
	u.detail.loading = false
	u.detail.items = []model.BucketAccess{{Bucket: "a", Permission: model.PermRead}, {Bucket: "b", Permission: model.PermRead}}
	u, _ = u.update(key("k"))
	if u.detail.cursor != 1 {
		t.Fatalf("k in user access went to %d", u.detail.cursor)
	}
	u, _ = u.update(key("K"))
	if usersModeOf(u) != usersKeys {
		t.Fatal("K did not open keys")
	}
	u.keys.loading = false
	u.keys.items = []model.AccessKey{{AccessKeyID: "one"}, {AccessKeyID: "two"}}
	u, _ = u.update(key("k"))
	if u.keys.cursor != 1 {
		t.Fatalf("k in keys went to %d", u.keys.cursor)
	}
	u, _ = u.update(key("h"))
	if usersModeOf(u) != usersDetail {
		t.Fatal("h did not leave keys")
	}
	u, _ = u.update(key("h"))
	if usersModeOf(u) != usersList {
		t.Fatal("h did not leave user access")
	}
}

func TestPickersWrap(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.mode = bucketDetailPickUser
	a.buckets.loading = false
	a.buckets.assign.users = []userItem{{name: "a"}, {name: "b"}, {name: "c"}}
	step(&a, key("up"))
	if a.buckets.assign.list.cursor != 2 {
		t.Fatalf("user picker up went to %d", a.buckets.assign.list.cursor)
	}
	u := newUsersModel(nil)
	setUsersMode(&u, usersDetailPickBucket)
	setPickerBuckets(&u, []bucketItem{{name: "a"}, {name: "b"}}...)
	u, _ = u.update(key("k"))
	if pickerCursor(u) != 1 {
		t.Fatalf("bucket picker up went to %d", pickerCursor(u))
	}
	setUsersMode(&u, usersCreateBuckets)
	u, _ = u.update(key("down"))
	if pickerCursor(u) != 0 {
		t.Fatalf("create bucket picker down went to %d", pickerCursor(u))
	}
	step(&a, key("esc"))
	step(&a, key("u"))
	step(&a, key("up"))
	if uploadChoice(a.buckets) != 1 {
		t.Fatalf("upload chooser up went to %d", uploadChoice(a.buckets))
	}
}

func TestCommandsPanelSkipsExplanationRowsAndWraps(t *testing.T) {
	c := newCommandsPanel(screenIDFiles, anyRow, nil, "", "")
	if c.items[c.cursor].press == "" {
		t.Fatal("cursor starts on a row that cannot run")
	}
	first := c.cursor
	c.update(key("up"))
	if c.cursor == first || c.items[c.cursor].press == "" {
		t.Fatalf("up from the first row went to %q", c.items[c.cursor].label)
	}
	for i := 0; i < len(c.items)*2; i++ {
		c.update(key("down"))
		if c.items[c.cursor].press == "" {
			t.Fatalf("cursor stopped on %q", c.items[c.cursor].label)
		}
	}
}

func TestNavigationGroupIsPerScreen(t *testing.T) {
	keys := func(s screenID) string {
		var out []string
		for _, a := range actionsFor(s, anyRow) {
			if a.group == "Navigation" {
				out = append(out, a.key+" "+a.label)
			}
		}
		return strings.Join(out, "\n")
	}
	files := keys(screenIDFiles)
	for _, want := range []string{"↑ | k Up (wraps)", "↓ | j Down (wraps)", "Home / End First / last", "Esc | ← | h Back", "Enter | → | l Open", "Tab Next view"} {
		if !strings.Contains(files, want) {
			t.Fatalf("Files navigation missing %q:\n%s", want, files)
		}
	}
	list := keys(screenIDBuckets)
	if strings.Contains(list, "Back") || strings.Contains(list, "Tab") {
		t.Fatalf("bucket list navigation shows Back or Tab:\n%s", list)
	}
}

// firstListedUser is the first user row a users screen shows.
func firstListedUser(t *testing.T, view string) string {
	t.Helper()
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.Index(line, "user-"); i >= 0 {
			return line[i : i+len("user-00")]
		}
	}
	t.Fatalf("no user rows:\n%s", ansi.Strip(view))
	return ""
}

// The users screens scroll like the bucket lists: the view moves only when
// the cursor leaves it, so moving back up does not scroll at once.
func TestUsersListKeepsItsScrollUntilTheCursorLeavesTheView(t *testing.T) {
	m := newUsersModel(nil)
	m.list.loading = false
	m.width, m.height = 80, 16
	for i := 0; i < 50; i++ {
		m.list.items = append(m.list.items, userItem{name: fmt.Sprintf("user-%02d", i)})
		m.detail.items = append(m.detail.items, model.BucketAccess{Bucket: fmt.Sprintf("user-%02d", i), Permission: model.PermRead})
	}
	m, _ = m.update(key("end"))
	first := firstListedUser(t, m.view())
	if first == "user-00" {
		t.Fatal("End did not scroll to the last user")
	}
	m, _ = m.update(key("k"))
	if got := firstListedUser(t, m.view()); got != first {
		t.Fatalf("moving up inside the view scrolled from %s to %s", first, got)
	}
	m, _ = m.update(key("home"))
	if got := firstListedUser(t, m.view()); got != "user-00" {
		t.Fatalf("Home shows %s first", got)
	}

	// The access list scrolls the same way.
	setUsersMode(&m, usersDetail)
	m.detail.user, m.detail.known = "alice", true
	m, _ = m.update(key("end"))
	first = firstListedUser(t, m.view())
	m, _ = m.update(key("k"))
	if got := firstListedUser(t, m.view()); got != first {
		t.Fatalf("access list: moving up inside the view scrolled from %s to %s", first, got)
	}
}
