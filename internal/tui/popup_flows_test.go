package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/httpresolve"
	"github.com/dcorbell/s3m/internal/model"
)

// assertPopupOver checks that view shows a popup titled title over the
// screen whose top border carries origin: the popup's border sits inside
// the frame, and the origin's top border is still on the first panel line.
func assertPopupOver(t *testing.T, view, title, origin string) {
	t.Helper()
	plain := ansi.Strip(view)
	lines := strings.Split(plain, "\n")
	if len(lines) < 3 || !strings.Contains(lines[1], "┤ "+origin+" ├") {
		t.Fatalf("origin %q is not behind the popup:\n%s", origin, plain)
	}
	found := false
	for _, line := range lines[2 : len(lines)-1] {
		if i := strings.Index(line, "╭─┤ "+title); i > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("no popup %q over the screen:\n%s", title, plain)
	}
	if !strings.Contains(lines[len(lines)-1], "╰") {
		t.Fatalf("the screen's bottom border is hidden:\n%s", plain)
	}
}

// popupLines is the text inside the popup titled title, one entry per row,
// without its borders or the screen around it.
func popupLines(t *testing.T, view, title string) []string {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	for i, line := range lines {
		at := strings.Index(line, "╭─┤ "+title)
		if at < 0 {
			continue
		}
		x := ansi.StringWidth(line[:at])
		end := strings.Index(line, "╮")
		w := ansi.StringWidth(line[:end]) + 1 - x
		var out []string
		for _, row := range lines[i+1:] {
			cell := ansi.Cut(row, x, x+w)
			if strings.HasPrefix(cell, "╰") {
				return out
			}
			out = append(out, strings.TrimSpace(strings.Trim(cell, "│")))
		}
		return out
	}
	t.Fatalf("no popup %q:\n%s", title, ansi.Strip(view))
	return nil
}

// popupJoined is the popup's text with its wrapped rows joined, for
// paths and links that wrap mid-word.
func popupJoined(t *testing.T, view, title string) string {
	t.Helper()
	return strings.Join(popupLines(t, view, title), "")
}

func TestSharePopupOpensOverFiles(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	if sharePopup(a.buckets) == nil {
		t.Fatal("share did not open")
	}
	assertPopupOver(t, a.View(), "Share link", "Files")
	step(&a, key("esc"))
	if sharePopup(a.buckets) != nil && sharePopup(a.buckets).active {
		t.Fatal("Esc on the expiry choice closes the popup")
	}
}

func TestPathPopupShowsAndCopiesThePath(t *testing.T) {
	a := layoutApp(100, 30)
	var copied string
	a.buckets.copyText = func(s string) error { copied = s; return nil }
	step(&a, key("i"))
	view := a.View()
	assertPopupOver(t, view, "Full path", "Files")
	if !strings.Contains(popupJoined(t, view, "Full path"), "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip") || !strings.Contains(ansi.Strip(view), "c copy") {
		t.Fatalf("path popup:\n%s", ansi.Strip(view))
	}
	step(&a, key("c"))
	if copied != "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip" || !strings.Contains(ansi.Strip(a.View()), "Path copied.") {
		t.Fatalf("copied %q:\n%s", copied, ansi.Strip(a.View()))
	}
	step(&a, key("esc"))
	if _, open := a.buckets.popup.(*pathPopup); open || strings.Contains(ansi.Strip(a.View()), "Full path") {
		t.Fatal("Esc closes the path popup")
	}
}

func TestTransferReviewOpensOverFilesAndOverwriteNeedsYes(t *testing.T) {
	a := layoutApp(100, 30)
	transferScene(&a, true)
	view := a.View()
	assertPopupOver(t, view, "Upload file", "Files")
	lines := popupLines(t, view, "Upload file")
	text := strings.Join(lines, " ")
	for _, want := range []string{"Destination exists", "yes"} {
		if !strings.Contains(text, want) {
			t.Fatalf("review missing %q:\n%s", want, ansi.Strip(view))
		}
	}
	// The From and To paths start in one column, whatever the label width.
	from, to := "/home/editor/renders/2026-11-2_ACM_v1.zip", "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip"
	fromCol, toCol := -1, -2
	for _, line := range lines {
		if hasRow(line, "From", from) {
			fromCol = ansi.StringWidth(line[:strings.Index(line, from)])
		}
		if hasRow(line, "To", to) {
			toCol = ansi.StringWidth(line[:strings.Index(line, to)])
		}
	}
	if fromCol != toCol {
		t.Fatalf("From and To are not aligned rows (columns %d and %d):\n%s", fromCol, toCol, ansi.Strip(view))
	}
	step(&a, key("enter"))
	if a.buckets.transfer.snap != nil {
		t.Fatal("overwrite started without yes")
	}
	step(&a, key("esc"))
	if reviewPopup(a.buckets) != nil {
		t.Fatal("Esc closes the review")
	}
}

func TestDownloadReviewOpensOverFilesWithThePathField(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("d"))
	if reviewPopup(a.buckets) == nil || !reviewPopup(a.buckets).editing {
		t.Fatal("d opens the download review with the path field")
	}
	assertPopupOver(t, a.View(), "Download file", "Files")
}

// While the download path is edited, the field scrolls inside the To row
// instead of being middle-truncated, so the end being typed stays in
// view. Review: #102 comment 4785344790.
func TestDownloadPathFieldScrollsWhileEditing(t *testing.T) {
	a := layoutApp(80, 24)
	step(&a, key("d"))
	r := reviewPopup(a.buckets)
	if r == nil || !r.editing {
		t.Fatal("d opens the download review with the path field")
	}
	long := "/home/alice/projects/example/exports/clients/acme/quarterly/2026/final/report-ending-HERE.pdf"
	r.path.SetValue(long)
	r.path.CursorEnd()
	for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
		if !strings.Contains(line, " To ") {
			continue
		}
		if strings.Contains(line, "…") {
			t.Fatalf("path field middle-truncated while editing: %q", line)
		}
		if !strings.Contains(line, "report-ending-HERE.pdf") {
			t.Fatalf("the end being edited is hidden: %q", line)
		}
		return
	}
	t.Fatalf("no To row:\n%s", ansi.Strip(a.View()))
}

// The path field scrolls with the cursor wherever it is, not only at the
// end. Review: #102 comment 4785344790 (follow-up).
func TestDownloadPathFieldFollowsTheCursor(t *testing.T) {
	long := "/home/alice/projects/example/exports/clients/acme/quarterly/2026/final/report-ending-HERE.pdf"
	for _, c := range []struct {
		name, want string
		place      func(a *App)
	}{
		{"home", "/home/alice/projects", func(a *App) { step(a, key("home")) }},
		{"middle", "clients/acme", func(a *App) {
			step(a, key("home"))
			for range 45 {
				step(a, key("right"))
			}
		}},
		{"one left of the end", "report-ending-HERE.pd", func(a *App) { step(a, key("end")); step(a, key("left")) }},
	} {
		a := layoutApp(80, 24)
		step(&a, key("d"))
		reviewPopup(a.buckets).path.SetValue(long)
		c.place(&a)
		found := false
		for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
			if !strings.Contains(line, " To ") {
				continue
			}
			found = true
			if strings.Contains(line, "…") || !strings.Contains(line, c.want) {
				t.Fatalf("%s: To row %q lacks %q", c.name, line, c.want)
			}
		}
		if !found {
			t.Fatalf("%s: no To row", c.name)
		}
	}
}

// Narrowing the terminal with the cursor inside the field's view refits
// the field: the To row is never cut and the cursor's text stays in view.
// Review: #111-7.
// A local failure in the transfer review is shown whole, wrapped in the
// panel: the cause at the end of a long path is never cut off.
// Review: 4785341704.
func TestTransferReviewShowsALongLocalErrorWhole(t *testing.T) {
	a := layoutApp(80, 24)
	step(&a, key("d"))
	long := "/home/alice/exports/clients/example/quarterly/2026/final/reports/report.pdf"
	reviewPopup(a.buckets).err = &os.PathError{Op: "write", Path: long, Err: syscall.ENOSPC}
	view := ansi.Strip(a.View())
	for _, want := range []string{"Error: write", "device"} {
		if !strings.Contains(view, want) {
			t.Fatalf("review is missing %q:\n%s", want, view)
		}
	}
}

func TestDownloadPathFieldRefitsOnResize(t *testing.T) {
	// Fits the field at 80 columns, not at 60.
	long := "/home/alice/exports/clients/acme/report-HERE.pdf"
	a := layoutApp(80, 24)
	step(&a, key("d"))
	reviewPopup(a.buckets).path.SetValue(long)
	step(&a, key("home"))
	for range 25 {
		step(&a, key("right"))
	}
	step(&a, tea.WindowSizeMsg{Width: 60, Height: 20})
	for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
		if !strings.Contains(line, " To ") {
			continue
		}
		if strings.Contains(line, "…") || !strings.Contains(line, "clients/acme") {
			t.Fatalf("To row after narrowing: %q", line)
		}
		return
	}
	t.Fatalf("no To row:\n%s", ansi.Strip(a.View()))
}

func TestTransferProgressUpdatesInsideItsPopup(t *testing.T) {
	a := layoutApp(100, 30)
	cancelled := false
	progressScene(&a, 10*1024*1024)
	a.buckets.transfer.task = task{running: true, cancel: func() { cancelled = true }}
	view := a.View()
	assertPopupOver(t, view, "Uploading", "Files")
	if !strings.Contains(strings.Join(popupLines(t, view, "Uploading"), " "), "18%") {
		t.Fatalf("progress:\n%s", ansi.Strip(view))
	}
	a.buckets.transfer.snap.store(transferProgress{done: 40 * 1024 * 1024, total: 56728371})
	step(&a, transferTickMsg{})
	if text := strings.Join(popupLines(t, a.View(), "Uploading"), " "); !strings.Contains(text, "74%") {
		t.Fatalf("progress did not update in the popup:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("esc"))
	if cancelled || !strings.Contains(ansi.Strip(a.View()), "Cancel the transfer? y/N") {
		t.Fatalf("Esc must ask first:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if cancelled || a.buckets.transfer.cancelAsk {
		t.Fatal("n keeps the transfer going")
	}
	step(&a, key("esc"))
	step(&a, key("y"))
	if !cancelled {
		t.Fatal("y cancels the transfer")
	}
}

func TestURLUploadIsOnePopupFromURLToReview(t *testing.T) {
	a := layoutApp(100, 30)
	urlScene(&a, "https://media.example.com/a.zip")
	if urlUploadPopup(a.buckets) == nil {
		t.Fatal("upload from URL did not open")
	}
	assertPopupOver(t, a.View(), "Upload from URL · 1/2", "Files")
	// The review arrives later and shows in the same popup.
	tag := "\"etag\""
	step(&a, urlUploadResolvedMsg{ID: urlUploadPopup(a.buckets).id, resolved: httpcopy.Resolved{URL: "https://media.example.com/a.zip", Key: "clients/acme/a.zip", BytesTotal: 10}, condition: &tag})
	view := a.View()
	assertPopupOver(t, view, "Upload from URL · 2/2", "Files")
	if text := strings.Join(popupLines(t, view, "Upload from URL"), " "); !strings.Contains(text, "Destination exists") || !strings.Contains(text, "s3://demo-media-archive/clients/acme/a.zip") {
		t.Fatalf("review:\n%s", ansi.Strip(view))
	}
	// Esc steps back to the URL as typed.
	step(&a, key("esc"))
	if urlUploadPopup(a.buckets) == nil || urlUploadPopup(a.buckets).phase != urlUploadPhaseInput || urlUploadPopup(a.buckets).urlInput.Value() != "https://media.example.com/a.zip" {
		t.Fatal("Esc on the review steps back to the URL")
	}
}

func TestFilePickerIsALargePopupOverTheDestination(t *testing.T) {
	a := layoutApp(100, 30)
	pickerScene(&a)
	view := a.View()
	assertPopupOver(t, view, "Upload to s3://demo-media-archive/clients/acme/", "Files")
	plain := ansi.Strip(view)
	if !strings.Contains(strings.Split(plain, "\n")[3], "s3://demo-media-archive/clients/acme") {
		t.Fatalf("the destination folder is hidden:\n%s", plain)
	}
	if text := strings.Join(popupLines(t, view, "Upload to"), "\n"); !strings.Contains(text, "▸ 2026-11-2_ACM_v1.zip") {
		t.Fatalf("picker list:\n%s", plain)
	}
	_, _, w := boxBounds(t, plain)
	if w != 80 {
		t.Fatalf("picker is %d wide, want 80", w)
	}
}

func TestAssignUserIsAListThenPermissionInOnePopup(t *testing.T) {
	a := layoutApp(100, 30)
	assignScene(&a)
	assertPopupOver(t, a.View(), "Assign user · 1/2", "Access")
	// Filter, typing j and k as letters.
	step(&a, key("/"))
	typeText(&a, "rjk")
	if a.buckets.assign.filter.query != "rjk" {
		t.Fatalf("filter took %q", a.buckets.assign.filter.query)
	}
	step(&a, key("esc"))
	step(&a, key("j"))
	step(&a, key("enter"))
	if a.buckets.mode != bucketDetailPickPerm || a.buckets.assign.user != "reviewer" {
		t.Fatalf("Enter did not choose reviewer: mode %d user %q", a.buckets.mode, a.buckets.assign.user)
	}
	view := a.View()
	assertPopupOver(t, view, "Assign user · 2/2", "Access")
	if text := strings.Join(popupLines(t, view, "Assign user"), " "); !hasRow(text, "User", "reviewer") || !strings.Contains(text, "[1] Read") {
		t.Fatalf("step 2:\n%s", ansi.Strip(view))
	}
	// Esc steps back to the list, cursor kept.
	step(&a, key("esc"))
	if a.buckets.mode != bucketDetailPickUser || a.buckets.assign.list.cursor != 1 {
		t.Fatalf("Esc on step 2 goes back to the list: mode %d cursor %d", a.buckets.mode, a.buckets.assign.list.cursor)
	}
	step(&a, key("enter"))
	step(&a, key("1"))
	if a.buckets.mode != bucketDetailConfirm {
		t.Fatal("choosing a permission goes on to the review")
	}
	step(&a, key("esc"))
	// Esc on step 1 closes.
	a = layoutApp(100, 30)
	assignScene(&a)
	step(&a, key("esc"))
	if a.buckets.mode != bucketDetail {
		t.Fatal("Esc on step 1 closes the popup")
	}
}

func TestAddBucketAccessIsAListThenPermissionInOnePopup(t *testing.T) {
	a := layoutApp(100, 30)
	addAccessScene(&a)
	assertPopupOver(t, a.View(), "Add bucket access · 1/2", "Bucket access · demo-uploader")
	step(&a, key("j"))
	step(&a, key("enter"))
	if usersModeOf(a.users) != usersDetailPickPerm || draftOf(a.users).bucket != "app-review-drop" {
		t.Fatalf("Enter: mode %d bucket %q", usersModeOf(a.users), draftOf(a.users).bucket)
	}
	assertPopupOver(t, a.View(), "Add bucket access · 2/2", "Bucket access · demo-uploader")
	step(&a, key("esc"))
	if usersModeOf(a.users) != usersDetailPickBucket || pickerCursor(a.users) != 1 {
		t.Fatal("Esc on step 2 goes back to the list with the cursor kept")
	}
	step(&a, key("enter"))
	step(&a, key("2"))
	if usersModeOf(a.users) != usersDetailReview || draftOf(a.users).permission != model.PermReadWrite {
		t.Fatal("choosing a permission goes on to the review")
	}
	step(&a, key("esc"))
	step(&a, key("a"))
	step(&a, key("esc"))
	if usersModeOf(a.users) != usersDetail {
		t.Fatal("Esc on step 1 closes the popup")
	}
}

func TestNewUserIsOnePopupOfFourSteps(t *testing.T) {
	var a App
	for n, want := range []usersMode{1: usersCreate, 2: usersCreateBuckets, 3: usersCreatePerm, 4: usersCreateReview} {
		if n == 0 {
			continue
		}
		a = layoutApp(100, 30)
		newUserScene(&a, n)
		if usersModeOf(a.users) != want {
			t.Fatalf("step %d: mode %d", n, usersModeOf(a.users))
		}
		assertPopupOver(t, a.View(), fmt.Sprintf("New user · %d/4", n), "Managed users")
	}
	text := strings.Join(popupLines(t, a.View(), "New user"), " ")
	for _, want := range []string{"editor-jo", "app-logs", "Read and upload"} {
		if !strings.Contains(text, want) {
			t.Fatalf("review missing %q:\n%s", want, ansi.Strip(a.View()))
		}
	}
	// Enter creates the user, as before.
	cmd := step(&a, key("enter"))
	if cmd == nil || !a.users.mutation.running {
		t.Fatal("Enter on the review must create the user")
	}
}

func TestNewUserBackKeepsEarlierAnswers(t *testing.T) {
	a := layoutApp(100, 30)
	newUserScene(&a, 4)
	step(&a, key("esc")) // to the permission
	if usersModeOf(a.users) != usersCreatePerm || draftOf(a.users).permission != model.PermReadWrite {
		t.Fatal("back to step 3 keeps the permission")
	}
	if text := strings.Join(popupLines(t, a.View(), "New user"), "\n"); !strings.Contains(text, "▸ [2] Read and upload") {
		t.Fatalf("the chosen permission is not marked:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("esc")) // to the bucket
	if usersModeOf(a.users) != usersCreateBuckets || draftOf(a.users).bucket != "app-logs" || pickerCursor(a.users) != 1 {
		t.Fatalf("back to step 2 keeps the bucket: cursor %d", pickerCursor(a.users))
	}
	step(&a, key("esc")) // to the name
	if usersModeOf(a.users) != usersCreate || draftOf(a.users).name != "editor-jo" {
		t.Fatal("back to step 1 keeps the name")
	}
	// Forward again: the bucket list reloads with the same bucket chosen.
	step(&a, key("enter"))
	step(&a, usersResultMsg{id: pickerRequest(a.users), kind: "buckets", buckets: []bucketItem{{name: "demo-media-archive"}, {name: "app-logs"}, {name: "app-review-drop"}}})
	if pickerCursor(a.users) != 1 {
		t.Fatalf("the reloaded list lost the chosen bucket: cursor %d", pickerCursor(a.users))
	}
	step(&a, key("enter"))
	step(&a, key("3"))
	if usersModeOf(a.users) != usersCreateReview || draftOf(a.users).bucket != "app-logs" || draftOf(a.users).permission != model.PermReadWriteDelete {
		t.Fatal("forward again keeps the bucket and takes the new permission")
	}
}

func TestCredentialsPopupClosesOnlyWithEnter(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	a := layoutApp(100, 30)
	credentialsScene(&a)
	view := a.View()
	assertPopupOver(t, view, "New credentials", "Managed users")
	if !strings.Contains(view, warnBorderStyle.Render("╭─")) {
		t.Fatal("the credentials popup is amber")
	}
	if strings.Contains(view, "sample-secret-not-a-credential") {
		t.Fatal("the secret shows before v")
	}
	for _, k := range []tea.KeyMsg{key("esc"), key("q")} {
		step(&a, k)
		if usersModeOf(a.users) != usersShowCreds || a.users.creds.secretKey == "" {
			t.Fatalf("%s closed the credentials", k)
		}
		if !strings.Contains(ansi.Strip(a.View()), "You won't see this secret again. Press Enter to close.") {
			t.Fatalf("%s did not warn:\n%s", k, ansi.Strip(a.View()))
		}
	}
	step(&a, key("enter"))
	if !a.users.creds.confirmExit || !strings.Contains(ansi.Strip(a.View()), "You won't see this secret again. Leave without saving?") {
		t.Fatalf("Enter on an unsaved secret asks:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("esc"))
	if a.users.creds.confirmExit || usersModeOf(a.users) != usersShowCreds {
		t.Fatal("Esc on the question stays")
	}
	step(&a, key("enter"))
	step(&a, key("a"))
	if usersModeOf(a.users) != usersList || a.users.creds.secretKey != "" || a.users.creds.accessKeyID != "" || a.users.creds.username != "" {
		t.Fatal("closing clears the credentials")
	}
}

func TestCredentialsPopupRevealCopyAndSave(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := layoutApp(100, 30)
	credentialsScene(&a)
	step(&a, key("v"))
	if !strings.Contains(strings.Join(popupLines(t, a.View(), "New credentials"), ""), "sample-secret-not-a-credential") {
		t.Fatal("v reveals the secret")
	}
	step(&a, key("v"))
	if strings.Contains(a.View(), "sample-secret-not-a-credential") {
		t.Fatal("v hides it again")
	}
	var copied string
	a.users.creds.copyText = func(s string) error { copied = s; return nil }
	step(&a, key("c"))
	if !strings.Contains(copied, "AWS_SECRET_ACCESS_KEY=sample-secret-not-a-credential") || !strings.Contains(ansi.Strip(a.View()), "Clipboard managers may keep a history.") {
		t.Fatalf("copied %q", copied)
	}
	// s edits the save path; an edited path asks before Esc drops it.
	step(&a, key("s"))
	path := t.TempDir() + "/editor-jo.json"
	a.users.creds.pathInput.SetValue(path)
	step(&a, key("esc"))
	if !a.users.creds.discard.asking {
		t.Fatal("Esc on an edited path asks")
	}
	step(&a, key("n"))
	step(&a, key("enter"))
	if !a.users.creds.saved || a.users.creds.savePath != path {
		t.Fatalf("save failed: %q", shownLine(a.users.creds.saveErr))
	}
	step(&a, key("enter"))
	if usersModeOf(a.users) != usersList || a.users.creds.secretKey != "" {
		t.Fatal("Enter closes a saved secret and clears it")
	}
}

func TestNewKeyCredentialsShowOverTheKeys(t *testing.T) {
	a := layoutApp(100, 30)
	setupUserKeys(&a)
	a.users.creds = newCredentials("demo-uploader", "EXAMPLEKEYID0003", "sample-secret-not-a-credential")
	a.users.creds.returnKeys = true
	setUsersMode(&a.users, usersShowCreds)
	assertPopupOver(t, a.View(), "New credentials", "Access keys · demo-uploader")
}

// Every text field with typed text asks before Esc drops it: n keeps the
// text, y drops it and leaves the field. An untouched field leaves at once.
func TestTextDialogsAskBeforeDiscardingTypedText(t *testing.T) {
	// press sends k and feeds back what it produces, so a close that
	// finishes in a later message (the URL upload's cancel) completes.
	press := func(a *App, k string) {
		for _, msg := range drain(step(a, key(k))) {
			step(a, msg)
		}
	}
	// The download path starts as the file's name in the working directory.
	downloadPath, err := filepath.Abs("2026-11-2_ACM_v1.zip")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		open    func(a *App)
		initial string             // the field's value when it opens
		text    string             // typed after opening
		afterN  string             // typed after n keeps the text
		inField func(a App) bool   // the field is open
		value   func(a App) string // the field's value
		left    func(a App) bool   // where leaving the field lands
	}{
		{"open by name", func(a *App) { setupBucketsList(a); step(a, key("o")) }, "", "abc", "d",
			func(a App) bool { return a.buckets.mode == bucketsOpenByName }, func(a App) string { return a.buckets.openInput.Value() },
			func(a App) bool { return a.buckets.mode == bucketsList }},
		{"create bucket", func(a *App) { setupBucketsList(a); step(a, key("c")) }, "", "abc", "d",
			func(a App) bool { return a.buckets.mode == bucketsCreate }, func(a App) string { return a.buckets.nameInput.Value() },
			func(a App) bool { return a.buckets.mode == bucketsList }},
		{"new folder", func(a *App) { step(a, key("n")) }, "", "abc", "d",
			func(a App) bool { return a.buckets.mode == bucketDetailAddFolder }, func(a App) string { return a.buckets.prefixInput.Value() },
			func(a App) bool { return a.buckets.mode == bucketDetail }},
		// Leaving the duration steps back to the choices, with the text gone.
		{"share custom duration", func(a *App) {
			if sharePopup(a.buckets) != nil && sharePopup(a.buckets).active {
				press(a, "esc") // close the choices
			}
			press(a, "s")
			for range 3 {
				step(a, key("down"))
			}
			step(a, key("enter"))
		}, "", "2", "0",
			func(a App) bool {
				return sharePopup(a.buckets) != nil && sharePopup(a.buckets).active && sharePopup(a.buckets).stage == shareCustom
			},
			func(a App) string { return sharePopup(a.buckets).customInput.Value() },
			func(a App) bool {
				return sharePopup(a.buckets).active && sharePopup(a.buckets).stage == shareChoose && sharePopup(a.buckets).customInput.Value() == ""
			}},
		// The suggested path counts as untouched.
		{"download path", func(a *App) { step(a, key("d")) }, downloadPath, "x", "y",
			func(a App) bool { return reviewPopup(a.buckets) != nil }, func(a App) string { return reviewPopup(a.buckets).path.Value() },
			func(a App) bool { return reviewPopup(a.buckets) == nil }},
		{"upload from URL", func(a *App) { urlScene(a, "") }, "", "https://x", "/a",
			func(a App) bool { return urlUploadPopup(a.buckets) != nil }, func(a App) string { return urlUploadPopup(a.buckets).urlInput.Value() },
			func(a App) bool { return urlUploadPopup(a.buckets) == nil }},
		// Letters, ! and vim keys type into the name.
		{"new user name", func(a *App) { usersListScene(a); step(a, key("c")) }, "", "editor-jo", "!jkhl",
			func(a App) bool { return usersModeOf(a.users) == usersCreate }, func(a App) string { return draftOf(a.users).name },
			func(a App) bool { return usersModeOf(a.users) == usersList }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			c.open(&a)
			if !c.inField(a) || c.value(a) != c.initial {
				t.Fatalf("did not open with %q:\n%s", c.initial, ansi.Strip(a.View()))
			}
			press(&a, "esc")
			if !c.left(a) {
				t.Fatalf("Esc on an untouched field leaves at once:\n%s", ansi.Strip(a.View()))
			}
			c.open(&a)
			typeText(&a, c.text)
			if got, want := c.value(a), c.initial+c.text; got != want {
				t.Fatalf("field holds %q, want %q", got, want)
			}
			press(&a, "esc")
			if !c.inField(a) || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
				t.Fatalf("Esc with typed text must ask:\n%s", ansi.Strip(a.View()))
			}
			press(&a, "n")
			if got, want := c.value(a), c.initial+c.text; !c.inField(a) || got != want {
				t.Fatalf("n keeps the text: field holds %q, want %q", got, want)
			}
			// Editing goes on where it stopped.
			typeText(&a, c.afterN)
			if got, want := c.value(a), c.initial+c.text+c.afterN; got != want {
				t.Fatalf("typing after n: field holds %q, want %q", got, want)
			}
			press(&a, "esc")
			if !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
				t.Fatalf("Esc asks again:\n%s", ansi.Strip(a.View()))
			}
			press(&a, "y")
			if !c.left(a) {
				t.Fatalf("y discards and leaves the field:\n%s", ansi.Strip(a.View()))
			}
		})
	}
}

func TestErrorDetailsOpenOverAPopupAndReturnToIt(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	denied := awstest.Denied("S3", "GetObject", "s3:GetObject")
	sharePopup(a.buckets).err = denied
	view := ansi.Strip(a.View())
	if !strings.Contains(view, "Not permitted") || !strings.Contains(view, "! details") {
		t.Fatalf("the denial is not a notice inside the popup:\n%s", view)
	}
	step(&a, key("!"))
	view = ansi.Strip(a.View())
	if !strings.Contains(view, "Error details") || !strings.Contains(view, "WHAT HAPPENED") {
		t.Fatalf("! did not open details over the popup:\n%s", view)
	}
	step(&a, key("esc"))
	if sharePopup(a.buckets) == nil || !sharePopup(a.buckets).active {
		t.Fatal("Esc from the details closed the popup")
	}
	assertPopupOver(t, a.View(), "Share link", "Files")
}

func TestShareChoiceStaysInViewOnASmallTerminal(t *testing.T) {
	a := layoutApp(60, 12)
	step(&a, key("s"))
	for range 3 {
		step(&a, key("j"))
	}
	if !strings.Contains(ansi.Strip(a.View()), "▸ Custom") {
		t.Fatalf("the chosen duration scrolled out of view:\n%s", ansi.Strip(a.View()))
	}
}

func TestTransferReviewKeepsPathsOnOneLine(t *testing.T) {
	a := layoutApp(60, 12)
	transferScene(&a, true)
	text := ansi.Strip(a.View())
	if !strings.Contains(text, "ACM_v1.zip") || strings.Contains(text, "→") {
		t.Fatalf("destination path must stay on one line with its file name:\n%s", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(strings.Trim(line, "│ ")) == "zip" {
			t.Fatalf("path wrapped mid-name:\n%s", text)
		}
	}
}

// A source URL too long for the review wraps under the value column, so
// "From" keeps the URL's start on its line and the URL reads whole. What
// reads whole is the redacted URL: the signed query is never shown.
func TestURLReviewWrapsALongSourceUnderItsValue(t *testing.T) {
	// A presigned-style link with fake values only, under a long path so
	// the redacted URL still wraps.
	url := "https://example-bucket.s3.us-east-1.amazonaws.com/exports/clients/acme/quarterly/2026-11-2_ACM_v1.zip" +
		"?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=EXAMPLEKEYID%2F20261202%2Fus-east-1%2Fs3%2Faws4_request" +
		"&X-Amz-Date=20261202T000000Z&X-Amz-Expires=3600&X-Amz-SignedHeaders=host&X-Amz-Signature=0000000000000000fake"
	for _, width := range []int{80, 100, 160} {
		a := layoutApp(width, 30)
		urlScene(&a, url)
		tag := "\"etag\""
		step(&a, urlUploadResolvedMsg{ID: urlUploadPopup(a.buckets).id, resolved: httpcopy.Resolved{URL: url, Key: "clients/acme/2026-11-2_ACM_v1.zip", BytesTotal: 56728371}, condition: &tag})
		lines := strings.Split(ansi.Strip(a.View()), "\n")
		from := -1
		for i, line := range lines {
			if strings.Contains(line, " From ") {
				from = i
				break
			}
		}
		if from < 0 {
			t.Fatalf("no From row at %d:\n%s", width, strings.Join(lines, "\n"))
		}
		at := strings.Index(lines[from], "https://")
		if at < 0 {
			t.Fatalf("From is alone on its line at %d: %q", width, lines[from])
		}
		column := ansi.StringWidth(lines[from][:at])
		// A row's value ends at the popup's right border.
		value := func(s string) string { s, _, _ = strings.Cut(s, "│"); return strings.TrimRight(s, " ") }
		got := value(lines[from][at:])
		for _, line := range lines[from+1:] {
			if strings.Contains(line, " To ") {
				break
			}
			cell := ansi.Cut(line, column, ansi.StringWidth(line))
			if lead := ansi.Cut(line, 0, column); !strings.HasSuffix(lead, strings.Repeat(" ", 6)) {
				t.Fatalf("continuation not under the value column at %d: %q", width, line)
			}
			got += value(cell)
		}
		if want := httpresolve.RedactURL(url); got != want {
			t.Fatalf("URL does not read whole at %d:\ngot  %q\nwant %q", width, got, want)
		}
	}
}

// The transfer popup's status fits at realistic sizes and rates: the
// amounts, the rate and the ETA all show, none cut short.
func TestTransferProgressFitsTheSmallPopup(t *testing.T) {
	const gib = 1 << 30
	for _, size := range [][2]int{{80, 24}, {100, 30}, {160, 40}} {
		a := layoutApp(size[0], size[1])
		a.buckets.transfer.snap = newProgressFeed(transferProgress{done: gib * 1505 / 10, total: gib * 10239 / 10})
		a.buckets.transfer.label = "Uploading 2026-11-2_ACM_v1.zip"
		a.buckets.transfer.meter.rate = 105.3 * (1 << 20)
		a.buckets.transfer.task = task{running: true, cancel: func() {}}
		text := strings.Join(popupLines(t, a.View(), "Uploading"), "\n")
		for _, want := range []string{"150.5 GiB / 1023.9 GiB", "105.3 MiB/s", "ETA 2h21m"} {
			if !strings.Contains(text, want) {
				t.Errorf("%dx%d: progress lacks %q:\n%s", size[0], size[1], want, text)
			}
		}
		if strings.Contains(text, "…") {
			t.Errorf("%dx%d: progress cut short:\n%s", size[0], size[1], text)
		}
	}
}
