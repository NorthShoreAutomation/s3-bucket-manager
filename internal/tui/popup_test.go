package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

// partialCases deliver each half-done failure the way the app receives it.
var partialCases = []struct {
	name  string
	title string
	want  string
	setup func(a *App)
}{
	{"user creation", "User creation stopped partway", `user "new-user" was created`, func(a *App) {
		a.screen = screenUsers
		a.users.list.loading = false
		setUsersMode(&a.users, usersCreateReview)
		a.users.mutation.id = 9
		step(a, usersResultMsg{id: 9, kind: "create", username: "new-user", err: &awsClient.PartialUserCreationError{Username: "new-user", Step: "attaching access", Err: awstest.Denied("IAM", "PutUserPolicy", "iam:PutUserPolicy")}})
	}},
	{"user deletion", "Deletion stopped partway", `"old-user" still exists`, func(a *App) {
		a.screen = screenUsers
		a.users.list.loading = false
		setUsersMode(&a.users, usersConfirmDelete)
		editUsersDraft(&a.users, func(d *usersDraft) { d.deleteUser = "old-user" })
		a.users.mutation.id = 9
		step(a, usersResultMsg{id: 9, kind: "delete", username: "old-user", err: &awsClient.PartialUserDeletionError{Username: "old-user", Step: "deleting keys", Completed: []string{"removed policy"}, Err: awstest.Denied("IAM", "DeleteAccessKey", "iam:DeleteAccessKey")}})
	}},
	{"bucket creation", "Bucket created partway", `bucket "new-bucket" was created`, func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsCreate
		step(a, bucketErrorMsg{kind: errCreate, err: &awsClient.PartialBucketCreationError{Bucket: "new-bucket", Err: awstest.Denied("S3", "PutPublicAccessBlock", "s3:PutBucketPublicAccessBlock")}})
	}},
	{"folder delete", "Deletion stopped partway", "1,200 objects were removed", func(a *App) {
		a.buckets.bulkDelete.task = task{running: true, id: 9}
		step(a, folderDeleteProgressMsg{deleted: 1200})
		step(a, bucketErrorMsg{err: awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject"), bucket: "demo-media-archive", task: 9})
	}},
	{"emptied bucket", "Bucket deletion stopped partway", "40 objects were removed", func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.bulkDelete.bucket = a.buckets.items[0] // captured at x
		a.buckets.bulkDelete.task = task{running: true, id: 9}
		step(a, deleteProgressMsg{deleted: 40})
		step(a, bucketErrorMsg{kind: errDeleteBucket, err: awstest.Denied("S3", "DeleteBucket", "s3:DeleteBucket"), task: 9})
	}},
	{"public rollback", "Public settings left changed", `grant for "public/" was not applied`, func(a *App) {
		openItem(&a.buckets).policyKnown, a.buckets.open.policyNote = true, ""
		a.buckets.errs.clear(errUsers)
		step(a, key("tab"))
		step(a, bucketErrorMsg{kind: errAccess, bucket: "demo-media-archive", err: &awsClient.PublicSettingsLoosenedError{Prefix: "public/", Err: errors.New("restore failed")}})
	}},
	{"credentials expired", "Credentials stopped working", "AWS now rejects them", func(a *App) {
		a.started = true
		a.buckets.loading = true
		step(a, bucketErrorMsg{kind: errBrowse, bucket: "demo-media-archive", prefix: a.buckets.files.prefix, request: a.buckets.files.load.next(), err: awstest.APIErr("S3", "ListObjectsV2", "ExpiredToken", "The provided token has expired.")})
	}},
}

func TestPartialFailuresOpenAPopupThatBlocksOtherKeys(t *testing.T) {
	for _, tc := range partialCases {
		t.Run(tc.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			tc.setup(&a)
			if failureOf(a) == nil {
				t.Fatalf("no popup:\n%s", ansi.Strip(a.View()))
			}
			view := a.View()
			plain := ansi.Strip(view)
			flat := strings.Join(strings.Fields(strings.ReplaceAll(plain, "│", " ")), " ")
			for _, want := range []string{"┤ " + tc.title + " ├", tc.want, "Done:", "Not done:", "Next:", "Enter ok ─ ! details"} {
				if !strings.Contains(flat, want) {
					t.Fatalf("missing %q:\n%s", want, plain)
				}
			}
			// Reported once: no status line or notice repeats it.
			if strings.Contains(plain, "Error:") || noticeCount(view) != 0 {
				t.Fatalf("reported twice:\n%s", plain)
			}
			assertFixtureBounds(t, view, 100, 30)
			assertNoRawIdentifiers(t, view)

			screen, mode, users := a.screen, a.buckets.mode, usersModeOf(a.users)
			for _, k := range []tea.KeyMsg{key("q"), key("x"), key("?"), key("p"), key("esc"), key("down"), key("U"), key("e"), key("E")} {
				step(&a, k)
			}
			if failureOf(a) == nil || a.screen != screen || a.buckets.mode != mode || usersModeOf(a.users) != users || commandsOf(a) != nil || profilesOf(a) != nil || quitPromptOpen(a) {
				t.Fatal("a key other than Enter or ! acted while the popup was open")
			}
			if strings.Contains(ansi.Strip(a.View()), "WHAT HAPPENED") {
				t.Fatal("e opened details")
			}
			step(&a, key("!"))
			if !strings.Contains(ansi.Strip(a.View()), "Error details") || !strings.Contains(ansi.Strip(a.View()), "WHAT HAPPENED") {
				t.Fatal("! did not show details")
			}
			step(&a, key("esc"))
			if failureOf(a) == nil || detailsOpen(a) {
				t.Fatal("Esc from details should return to the popup")
			}
			step(&a, key("enter"))
			if failureOf(a) != nil {
				t.Fatal("Enter did not dismiss the popup")
			}
			if strings.Contains(ansi.Strip(a.View()), tc.title) {
				t.Fatal("popup still drawn after dismissal")
			}
		})
	}
}

func TestPlainDenialsAndStartupCredentialFailuresOpenNoPopup(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, bucketErrorMsg{kind: errDelete, err: awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")})
	if failureOf(a) != nil {
		t.Fatal("a plain denial opened a popup")
	}
	if noticeCount(a.View()) != 1 {
		t.Fatalf("plain denial should be a notice:\n%s", ansi.Strip(a.View()))
	}

	// A folder delete stopped before removing anything is not partial.
	a = layoutApp(100, 30)
	a.buckets.bulkDelete.task = task{running: true, id: 9}
	step(&a, bucketErrorMsg{err: awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject"), bucket: "demo-media-archive", task: 9})
	if failureOf(a) != nil {
		t.Fatal("a delete that removed nothing opened a popup")
	}

	// Credentials that never worked are a startup error, not an expiry.
	a = layoutApp(100, 30)
	a.started = false
	a.buckets.loading = true
	step(&a, bucketErrorMsg{kind: errBrowse, bucket: "demo-media-archive", prefix: a.buckets.files.prefix, request: a.buckets.files.load.next(), err: awstest.APIErr("S3", "ListObjectsV2", "ExpiredToken", "The provided token has expired.")})
	if failureOf(a) != nil {
		t.Fatal("credentials failing at startup opened the expiry popup")
	}
}

func TestSuccessfulLoadMarksTheSessionStarted(t *testing.T) {
	a := layoutApp(100, 30)
	a.started = false
	a.buckets.loading = true
	step(&a, browseLoadedMsg{bucket: "demo-media-archive", prefix: a.buckets.files.prefix, request: a.buckets.files.load.next()})
	if !a.started {
		t.Fatal("a successful listing did not mark the session started")
	}
}

// A bulk delete that fails after q asked to quit shows its popup over the
// quit prompt, so the next keys go to the popup that is drawn, not to the
// hidden prompt.
func TestPopupOverQuitPromptTakesTheKeys(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.bulkDelete.task = task{running: true, id: 9}
	step(&a, folderDeleteProgressMsg{deleted: 1200})
	step(&a, key("q"))
	if !quitPromptOpen(a) {
		t.Fatal("q during a delete did not ask to quit")
	}
	step(&a, bucketErrorMsg{err: awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject"), bucket: "demo-media-archive", task: 9})
	if failureOf(a) == nil {
		t.Fatal("no popup for the stopped delete")
	}
	if !strings.Contains(ansi.Strip(a.View()), "Deletion stopped partway") {
		t.Fatalf("popup not drawn:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("!"))
	if failureOf(a) == nil || !detailsOpen(a) {
		t.Fatalf("! did not open the drawn popup's details (popup %v, quit prompt %v)", failureOf(a) != nil, quitPromptOpen(a))
	}
	step(&a, key("esc"))
	step(&a, key("enter"))
	if failureOf(a) != nil {
		t.Fatal("Enter did not close the popup")
	}
	if !quitPromptOpen(a) {
		t.Fatal("the quit prompt was lost behind the popup")
	}
	if !strings.Contains(ansi.Strip(a.View()), "Cancel task and quit?") {
		t.Fatalf("quit prompt not drawn after the popup closed:\n%s", ansi.Strip(a.View()))
	}
}

// The quit prompt keeps both its keys in the border at every width: y to
// quit and the way to stay.
func TestQuitPromptShowsBothKeysWhenNarrow(t *testing.T) {
	for _, width := range []int{60, 80, 100} {
		a := layoutApp(width, 24)
		a.buckets.bulkDelete.task = task{running: true, id: 9}
		step(&a, key("q"))
		if !quitPromptOpen(a) {
			t.Fatal("q during a delete did not ask to quit")
		}
		var border string
		for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
			if strings.Contains(line, "╰─ y ") {
				border = line
			}
		}
		if !strings.Contains(border, "y cancel and quit") || !strings.Contains(border, "stay") {
			t.Errorf("at %d the quit prompt's border is %q", width, border)
		}
	}
}

// The bucket-deletion popup names the bucket being deleted, not the one
// under the cursor when the error arrives: r during a delete reloads the
// list, and the cursor can then move. Review: #98 comment 4785342756.
func TestBucketDeletionPopupNamesTheDeletedBucket(t *testing.T) {
	a := layoutApp(100, 30)
	a.screen = screenBuckets
	a.buckets.mode = bucketsList
	a.buckets.loading = false
	a.buckets.items = []bucketItem{{name: "alpha"}, {name: "beta"}}
	a.buckets.list.cursor = 0
	step(&a, key("x"))
	if a.buckets.mode != bucketsConfirmDeleteNonEmpty {
		t.Fatalf("x did not ask to confirm: mode %d", a.buckets.mode)
	}
	// The confirmed delete is running; the list is usable again.
	a.buckets.mode = bucketsList
	a.buckets.bulkDelete.task = task{running: true, id: 9}
	step(&a, key("j"))
	if got := a.buckets.currentBucketName(); got != "beta" {
		t.Fatalf("cursor on %q, want beta", got)
	}
	step(&a, deleteProgressMsg{deleted: 5})
	step(&a, bucketErrorMsg{kind: errDeleteBucket, err: awstest.Denied("S3", "DeleteBucket", "s3:DeleteBucket"), task: 9})
	if failureOf(a) == nil {
		t.Fatalf("no popup:\n%s", ansi.Strip(a.View()))
	}
	flat := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(a.View()), "│", " ")), " ")
	if !strings.Contains(flat, `"alpha"`) || strings.Contains(flat, `"beta"`) {
		t.Fatalf("popup does not name alpha:\n%s", flat)
	}
}

// A second x while a bucket delete runs is refused, and the popup still
// names the bucket the running delete is about, carried in its error.
// Review: #98 comment 4785342756 (follow-up).
func TestSecondDeleteWhileOneRunsIsRefused(t *testing.T) {
	a := layoutApp(100, 30)
	a.screen = screenBuckets
	a.buckets.mode = bucketsList
	a.buckets.loading = false
	a.buckets.items = []bucketItem{{name: "alpha"}, {name: "beta"}}
	a.buckets.list.cursor = 0
	step(&a, key("x"))
	a.buckets.mode = bucketsList
	a.buckets.bulkDelete.task = task{running: true, id: 9}
	step(&a, key("j"))
	step(&a, key("x"))
	if a.buckets.mode == bucketsConfirmDeleteNonEmpty || a.buckets.bulkDelete.bucket.name != "alpha" {
		t.Fatalf("x during a delete opened a confirm: mode %d, deleting %q", a.buckets.mode, a.buckets.bulkDelete.bucket.name)
	}
	if !strings.Contains(ansi.Strip(a.View()), "A bucket deletion is still running") {
		t.Fatalf("no status line:\n%s", ansi.Strip(a.View()))
	}
	// Even with deleteBucket changed, the error names its own bucket.
	a.buckets.bulkDelete.bucket = bucketItem{name: "beta"}
	step(&a, deleteProgressMsg{deleted: 5})
	step(&a, bucketErrorMsg{kind: errDeleteBucket, bucket: "alpha", err: awstest.Denied("S3", "DeleteBucket", "s3:DeleteBucket"), task: 9})
	if failureOf(a) == nil {
		t.Fatalf("no popup:\n%s", ansi.Strip(a.View()))
	}
	flat := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(a.View()), "│", " ")), " ")
	if !strings.Contains(flat, `"alpha"`) || strings.Contains(flat, `"beta"`) {
		t.Fatalf("popup does not name alpha:\n%s", flat)
	}
}
