package tui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/progress"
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
	if a.buckets.share == nil {
		t.Fatal("share did not open")
	}
	assertPopupOver(t, a.View(), "Share link", "Files")
	step(&a, key("esc"))
	if a.buckets.share != nil && a.buckets.share.active {
		t.Fatal("Esc on the expiry choice closes the popup")
	}
}

func TestShareCustomDurationAsksBeforeDiscarding(t *testing.T) {
	m, _ := newTestShare(time.Time{})
	for range 3 {
		m, _ = m.Update(key("down"))
	}
	m, _ = m.Update(key("enter"))
	m, _ = m.Update(key("2"))
	m, _ = m.Update(key("esc"))
	if m.stage != shareCustom || !strings.Contains(ansi.Strip(m.View(100, 29)), discardQuestion) {
		t.Fatalf("Esc with a typed duration must ask:\n%s", ansi.Strip(m.View(100, 29)))
	}
	m, _ = m.Update(key("n"))
	if m.stage != shareCustom || m.customInput.Value() != "2" {
		t.Fatal("n keeps the typed duration")
	}
	m, _ = m.Update(key("esc"))
	m, _ = m.Update(key("y"))
	if m.stage != shareChoose || m.customInput.Value() != "" {
		t.Fatal("y discards and steps back to the choices")
	}
	// An empty field steps back at once.
	m, _ = m.Update(key("enter"))
	m, _ = m.Update(key("esc"))
	if m.stage != shareChoose {
		t.Fatal("Esc on an empty duration steps back without asking")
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
	if a.buckets.inspectText != "" || strings.Contains(ansi.Strip(a.View()), "Full path") {
		t.Fatal("Esc closes the path popup")
	}
}

// transferScene starts an upload review of a local file over Files and,
// with exists, reports that the destination already exists.
func transferScene(a *App, exists bool) {
	next, _ := a.buckets.prepareLocalUpload("/home/editor/renders/2026-11-2_ACM_v1.zip")
	a.buckets = next
	var etag *string
	if exists {
		tag := "\"etag\""
		etag = &tag
	}
	step(a, transferCheckedMsg{id: a.buckets.transferReview.id, condition: etag})
}

// progressScene shows an upload part way through.
func progressScene(a *App, done int64) {
	snap := &atomic.Pointer[progress.Snapshot]{}
	snap.Store(&progress.Snapshot{Done: done, Total: 56728371})
	a.buckets.transferSnap = snap
	a.buckets.transferLabel = "Uploading 2026-11-2_ACM_v1.zip"
	a.buckets.transferRate = 4.2 * 1024 * 1024
	a.buckets.transferCancel = func() {}
}

func TestTransferReviewOpensOverFilesAndOverwriteNeedsYes(t *testing.T) {
	a := layoutApp(100, 30)
	transferScene(&a, true)
	view := a.View()
	assertPopupOver(t, view, "Upload file", "Files")
	text := strings.Join(popupLines(t, view, "Upload file"), " ")
	for _, want := range []string{"From  /home/editor/renders/2026-11-2_ACM_v1.zip", "To    s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip", "Destination exists", "yes"} {
		if !strings.Contains(text, want) {
			t.Fatalf("review missing %q:\n%s", want, ansi.Strip(view))
		}
	}
	step(&a, key("enter"))
	if a.buckets.transferSnap != nil {
		t.Fatal("overwrite started without yes")
	}
	step(&a, key("esc"))
	if a.buckets.transferReview != nil {
		t.Fatal("Esc closes the review")
	}
}

func TestTransferReviewAsksBeforeDroppingAnEditedPath(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("d"))
	if a.buckets.transferReview == nil || !a.buckets.transferReview.editing {
		t.Fatal("d opens the download review with the path field")
	}
	assertPopupOver(t, a.View(), "Download file", "Files")
	step(&a, key("x"))
	step(&a, key("esc"))
	if a.buckets.transferReview == nil || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
		t.Fatalf("Esc on an edited path must ask:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if a.buckets.transferReview == nil || !strings.HasSuffix(a.buckets.transferReview.path.Value(), "x") {
		t.Fatal("n keeps the edited path")
	}
	step(&a, key("esc"))
	step(&a, key("y"))
	if a.buckets.transferReview != nil {
		t.Fatal("y discards the review")
	}
	// The suggested path, unchanged, closes at once.
	step(&a, key("d"))
	step(&a, key("esc"))
	if a.buckets.transferReview != nil {
		t.Fatal("Esc with the suggested path closes at once")
	}
}

func TestTransferProgressUpdatesInsideItsPopup(t *testing.T) {
	a := layoutApp(100, 30)
	cancelled := false
	progressScene(&a, 10*1024*1024)
	a.buckets.transferCancel = func() { cancelled = true }
	view := a.View()
	assertPopupOver(t, view, "Uploading", "Files")
	if !strings.Contains(strings.Join(popupLines(t, view, "Uploading"), " "), "18%") {
		t.Fatalf("progress:\n%s", ansi.Strip(view))
	}
	a.buckets.transferSnap.Store(&progress.Snapshot{Done: 40 * 1024 * 1024, Total: 56728371})
	step(&a, transferTickMsg{})
	if text := strings.Join(popupLines(t, a.View(), "Uploading"), " "); !strings.Contains(text, "74%") {
		t.Fatalf("progress did not update in the popup:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("esc"))
	if cancelled || !strings.Contains(ansi.Strip(a.View()), "Cancel the transfer? y/N") {
		t.Fatalf("Esc must ask first:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if cancelled || a.buckets.cancelAsk {
		t.Fatal("n keeps the transfer going")
	}
	step(&a, key("esc"))
	step(&a, key("y"))
	if !cancelled {
		t.Fatal("y cancels the transfer")
	}
}

// urlScene opens upload from URL over Files and types a URL.
func urlScene(a *App, url string) {
	step(a, key("u"))
	step(a, key("tab"))
	step(a, key("enter"))
	for _, r := range url {
		step(a, key(string(r)))
	}
}

// urlReviewScene moves the URL upload on to its review, as a resolved
// source would.
func urlReviewScene(a *App) {
	urlScene(a, "https://media.example.com/exports/2026-11-2_ACM_v1.zip")
	tag := "\"etag\""
	step(a, urlUploadResolvedMsg{ID: a.buckets.urlUpload.id, resolved: httpcopy.Resolved{URL: "https://media.example.com/exports/2026-11-2_ACM_v1.zip", Key: "clients/acme/2026-11-2_ACM_v1.zip", BytesTotal: 56728371}, condition: &tag})
}

// pickerScene opens the local file picker with sample files.
func pickerScene(a *App) {
	a.buckets.showFilePicker = true
	fp := filePickerModel{path: "/home/editor/renders/acme", width: a.width, height: a.height - 1}
	fp.items = []localFileItem{{name: "drafts", isDir: true}, {name: "2026-11-2_ACM_v1.zip", size: 56728371}, {name: "ACME-spot-final-30s.mov", size: 912 * 1024 * 1024}, {name: "notes.txt", size: 912}}
	fp.allItems = append([]localFileItem(nil), fp.items...)
	fp.cursor = 1
	a.buckets.filePicker = fp
}

func TestURLUploadIsOnePopupFromURLToReview(t *testing.T) {
	a := layoutApp(100, 30)
	urlScene(&a, "https://media.example.com/a.zip")
	if a.buckets.urlUpload == nil {
		t.Fatal("upload from URL did not open")
	}
	assertPopupOver(t, a.View(), "Upload from URL · 1/2", "Files")
	// The review arrives later and shows in the same popup.
	tag := "\"etag\""
	step(&a, urlUploadResolvedMsg{ID: a.buckets.urlUpload.id, resolved: httpcopy.Resolved{URL: "https://media.example.com/a.zip", Key: "clients/acme/a.zip", BytesTotal: 10}, condition: &tag})
	view := a.View()
	assertPopupOver(t, view, "Upload from URL · 2/2", "Files")
	if text := strings.Join(popupLines(t, view, "Upload from URL"), " "); !strings.Contains(text, "Destination exists") || !strings.Contains(text, "s3://demo-media-archive/clients/acme/a.zip") {
		t.Fatalf("review:\n%s", ansi.Strip(view))
	}
	// Esc steps back to the URL as typed.
	step(&a, key("esc"))
	if a.buckets.urlUpload == nil || a.buckets.urlUpload.phase != urlUploadPhaseInput || a.buckets.urlUpload.urlInput.Value() != "https://media.example.com/a.zip" {
		t.Fatal("Esc on the review steps back to the URL")
	}
}

func TestURLUploadAsksBeforeDiscardingATypedURL(t *testing.T) {
	a := layoutApp(100, 30)
	urlScene(&a, "https://x")
	step(&a, key("esc"))
	if a.buckets.urlUpload == nil || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
		t.Fatalf("Esc with a typed URL must ask:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if a.buckets.urlUpload == nil || a.buckets.urlUpload.urlInput.Value() != "https://x" {
		t.Fatal("n keeps the URL")
	}
	step(&a, key("esc"))
	cmd := step(&a, key("y"))
	if cmd == nil {
		t.Fatal("y must cancel the upload")
	}
	step(&a, cmd())
	if a.buckets.urlUpload != nil {
		t.Fatal("the popup closes after y")
	}
	// An empty field closes at once.
	urlScene(&a, "")
	cmd = step(&a, key("esc"))
	if cmd == nil {
		t.Fatal("Esc on an empty URL closes at once")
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

// assignScene opens Assign user on the Access tab with three users listed.
func assignScene(a *App) {
	a.buckets.clearError("users")
	step(a, key("tab"))
	step(a, key("a"))
	step(a, userPickerLoadedMsg{bucket: "demo-media-archive", items: []userItem{{name: "demo-uploader"}, {name: "reviewer"}, {name: "render-farm"}}})
}

// addAccessScene opens Add bucket access for a user with buckets listed.
func addAccessScene(a *App) {
	a.screen = screenUsers
	a.users.loading = false
	a.users.items = []userItem{{name: "demo-uploader", keyCount: 1, keyCountKnown: true, created: "2026-06-30"}}
	a.users.mode = usersDetail
	a.users.detailUser = "demo-uploader"
	a.users.detailKnown = true
	a.users.detailAccess = []model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermReadWrite}}
	step(a, key("a"))
	step(a, usersResultMsg{id: a.users.pickerRequest, kind: "buckets", username: "demo-uploader", buckets: []bucketItem{{name: "app-logs", region: "us-west-2"}, {name: "app-review-drop", region: "us-east-1"}}})
}

func TestAssignUserIsAListThenPermissionInOnePopup(t *testing.T) {
	a := layoutApp(100, 30)
	assignScene(&a)
	assertPopupOver(t, a.View(), "Assign user · 1/2", "Access")
	// Filter, typing j and k as letters.
	step(&a, key("/"))
	for _, r := range "rjk" {
		step(&a, key(string(r)))
	}
	if a.buckets.userPickerFilter.query != "rjk" {
		t.Fatalf("filter took %q", a.buckets.userPickerFilter.query)
	}
	step(&a, key("esc"))
	step(&a, key("j"))
	step(&a, key("enter"))
	if a.buckets.mode != bucketDetailPickPerm || a.buckets.pendingUser != "reviewer" {
		t.Fatalf("Enter did not choose reviewer: mode %d user %q", a.buckets.mode, a.buckets.pendingUser)
	}
	view := a.View()
	assertPopupOver(t, view, "Assign user · 2/2", "Access")
	if text := strings.Join(popupLines(t, view, "Assign user"), " "); !strings.Contains(text, "User: reviewer") || !strings.Contains(text, "[1] Read") {
		t.Fatalf("step 2:\n%s", ansi.Strip(view))
	}
	// Esc steps back to the list, cursor kept.
	step(&a, key("esc"))
	if a.buckets.mode != bucketDetailPickUser || a.buckets.userPickerCursor != 1 {
		t.Fatalf("Esc on step 2 goes back to the list: mode %d cursor %d", a.buckets.mode, a.buckets.userPickerCursor)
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
	if a.users.mode != usersDetailPickPerm || a.users.pendingBucket != "app-review-drop" {
		t.Fatalf("Enter: mode %d bucket %q", a.users.mode, a.users.pendingBucket)
	}
	assertPopupOver(t, a.View(), "Add bucket access · 2/2", "Bucket access · demo-uploader")
	step(&a, key("esc"))
	if a.users.mode != usersDetailPickBucket || a.users.pickerCursor != 1 {
		t.Fatal("Esc on step 2 goes back to the list with the cursor kept")
	}
	step(&a, key("enter"))
	step(&a, key("2"))
	if a.users.mode != usersDetailReview || a.users.pendingPermission != model.PermReadWrite {
		t.Fatal("choosing a permission goes on to the review")
	}
	step(&a, key("esc"))
	step(&a, key("a"))
	step(&a, key("esc"))
	if a.users.mode != usersDetail {
		t.Fatal("Esc on step 1 closes the popup")
	}
}

// usersListScene is the users list with two managed users.
func usersListScene(a *App) {
	a.screen = screenUsers
	a.users.loading = false
	a.users.items = []userItem{{name: "demo-uploader", keyCount: 1, keyCountKnown: true, created: "2026-06-30"}, {name: "reviewer", keyCount: 2, keyCountKnown: true, created: "2026-07-14"}}
}

// newUserScene runs the New user wizard to step n.
func newUserScene(a *App, n int) {
	usersListScene(a)
	step(a, key("c"))
	if n == 1 {
		for _, r := range "editor-jo" {
			step(a, key(string(r)))
		}
		return
	}
	for _, r := range "editor-jo" {
		step(a, key(string(r)))
	}
	step(a, key("enter"))
	step(a, usersResultMsg{id: a.users.pickerRequest, kind: "buckets", buckets: []bucketItem{{name: "demo-media-archive", region: "us-west-2"}, {name: "app-logs", region: "us-west-2"}, {name: "app-review-drop", region: "us-east-1"}}})
	if n == 2 {
		return
	}
	step(a, key("j"))
	step(a, key("enter"))
	if n == 3 {
		return
	}
	step(a, key("2"))
}

func TestNewUserIsOnePopupOfFourSteps(t *testing.T) {
	var a App
	for n, want := range []usersMode{1: usersCreate, 2: usersCreateBuckets, 3: usersCreatePerm, 4: usersCreateReview} {
		if n == 0 {
			continue
		}
		a = layoutApp(100, 30)
		newUserScene(&a, n)
		if a.users.mode != want {
			t.Fatalf("step %d: mode %d", n, a.users.mode)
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
	if cmd == nil || !a.users.mutating {
		t.Fatal("Enter on the review must create the user")
	}
}

func TestNewUserBackKeepsEarlierAnswers(t *testing.T) {
	a := layoutApp(100, 30)
	newUserScene(&a, 4)
	step(&a, key("esc")) // to the permission
	if a.users.mode != usersCreatePerm || a.users.pendingPermission != model.PermReadWrite {
		t.Fatal("back to step 3 keeps the permission")
	}
	if text := strings.Join(popupLines(t, a.View(), "New user"), "\n"); !strings.Contains(text, "▸ [2] Read and upload") {
		t.Fatalf("the chosen permission is not marked:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("esc")) // to the bucket
	if a.users.mode != usersCreateBuckets || a.users.pendingBucket != "app-logs" || a.users.pickerCursor != 1 {
		t.Fatalf("back to step 2 keeps the bucket: cursor %d", a.users.pickerCursor)
	}
	step(&a, key("esc")) // to the name
	if a.users.mode != usersCreate || a.users.nameInput.Value() != "editor-jo" {
		t.Fatal("back to step 1 keeps the name")
	}
	// Forward again: the bucket list reloads with the same bucket chosen.
	step(&a, key("enter"))
	step(&a, usersResultMsg{id: a.users.pickerRequest, kind: "buckets", buckets: []bucketItem{{name: "demo-media-archive"}, {name: "app-logs"}, {name: "app-review-drop"}}})
	if a.users.pickerCursor != 1 {
		t.Fatalf("the reloaded list lost the chosen bucket: cursor %d", a.users.pickerCursor)
	}
	step(&a, key("enter"))
	step(&a, key("3"))
	if a.users.mode != usersCreateReview || a.users.pendingBucket != "app-logs" || a.users.pendingPermission != model.PermReadWriteDelete {
		t.Fatal("forward again keeps the bucket and takes the new permission")
	}
}

func TestNewUserEscOnStepOneAsksWhenANameWasTyped(t *testing.T) {
	a := layoutApp(100, 30)
	newUserScene(&a, 1)
	step(&a, key("esc"))
	if a.users.mode != usersCreate || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
		t.Fatalf("Esc with a typed name must ask:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if a.users.mode != usersCreate || a.users.nameInput.Value() != "editor-jo" {
		t.Fatal("n keeps the name")
	}
	// Letters, ! and vim keys type into the field.
	for _, r := range "!jkhl" {
		step(&a, key(string(r)))
	}
	if a.users.nameInput.Value() != "editor-jo!jkhl" {
		t.Fatalf("field took %q", a.users.nameInput.Value())
	}
	step(&a, key("esc"))
	step(&a, key("y"))
	if a.users.mode != usersList {
		t.Fatal("y cancels the wizard")
	}
	// An empty name cancels at once.
	step(&a, key("c"))
	step(&a, key("esc"))
	if a.users.mode != usersList {
		t.Fatal("Esc on an empty name cancels at once")
	}
}

// credentialsScene shows a new user's credentials over the users list.
func credentialsScene(a *App) {
	usersListScene(a)
	step(a, credentialsMsg{username: "editor-jo", accessKeyID: "EXAMPLEKEYID0003", secretKey: "sample-secret-not-a-credential"})
	a.users.creds.savePath = "/home/editor/.s3m/credentials/editor-jo-EXAMPLEKEYID0003.json"
	a.users.creds.pathInput.SetValue(a.users.creds.savePath)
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
		if a.users.mode != usersShowCreds || a.users.creds.secretKey == "" {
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
	if a.users.creds.confirmExit || a.users.mode != usersShowCreds {
		t.Fatal("Esc on the question stays")
	}
	step(&a, key("enter"))
	step(&a, key("a"))
	if a.users.mode != usersList || a.users.creds.secretKey != "" || a.users.creds.accessKeyID != "" || a.users.creds.username != "" {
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
		t.Fatalf("save failed: %q", a.users.creds.saveError)
	}
	step(&a, key("enter"))
	if a.users.mode != usersList || a.users.creds.secretKey != "" {
		t.Fatal("Enter closes a saved secret and clears it")
	}
}

func TestNewKeyCredentialsShowOverTheKeys(t *testing.T) {
	a := layoutApp(100, 30)
	setupUserKeys(&a)
	a.users.creds = newCredentials("demo-uploader", "EXAMPLEKEYID0003", "sample-secret-not-a-credential")
	a.users.creds.returnKeys = true
	a.users.mode = usersShowCreds
	assertPopupOver(t, a.View(), "New credentials", "Access keys · demo-uploader")
}

func TestTextDialogsAskBeforeDiscardingTypedText(t *testing.T) {
	cases := []struct {
		name  string
		open  func(a *App)
		mode  bucketsMode
		after bucketsMode
	}{
		{"open by name", func(a *App) { setupBucketsList(a); step(a, key("o")) }, bucketsOpenByName, bucketsList},
		{"create bucket", func(a *App) { setupBucketsList(a); step(a, key("c")) }, bucketsCreate, bucketsList},
		{"new folder", func(a *App) { step(a, key("n")) }, bucketDetailAddFolder, bucketDetail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			c.open(&a)
			if a.buckets.mode != c.mode {
				t.Fatalf("mode %d, want %d", a.buckets.mode, c.mode)
			}
			// Empty: Esc closes at once.
			step(&a, key("esc"))
			if a.buckets.mode != c.after {
				t.Fatal("Esc on an empty field closes at once")
			}
			c.open(&a)
			for _, r := range "abc" {
				step(&a, key(string(r)))
			}
			step(&a, key("esc"))
			if a.buckets.mode != c.mode || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
				t.Fatalf("Esc with typed text must ask:\n%s", ansi.Strip(a.View()))
			}
			step(&a, key("n"))
			if a.buckets.mode != c.mode {
				t.Fatal("n keeps editing")
			}
			step(&a, key("esc"))
			step(&a, key("y"))
			if a.buckets.mode != c.after {
				t.Fatal("y discards and closes")
			}
		})
	}
}

func TestErrorDetailsOpenOverAPopupAndReturnToIt(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	denied := awstest.Denied("S3", "GetObject", "s3:GetObject")
	a.buckets.share.err, a.buckets.share.errText = denied, errorLine(denied)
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
	if a.buckets.share == nil || !a.buckets.share.active {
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
	if !strings.Contains(ansi.Strip(a.View()), "> Custom") {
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
