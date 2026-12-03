package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/model"
)

// These fixtures render sample data only. They never call live services or a clipboard.
func screenFixture(width, height int) App {
	a := NewApp(nil)
	step(&a, tea.WindowSizeMsg{Width: width, Height: height})
	a.buckets.loading = false
	a.users.list.loading = false
	setBuckets(&a.buckets, []bucketItem{{name: "example-bucket", region: "us-west-2", created: "2026-01-02", statsKnown: true, accessKnown: true}}...)
	*openItem(&a.buckets) = a.buckets.items[0] // the bucket the detail modes show
	a.buckets.files.prefix = "資料/" + strings.Repeat("long-folder/", 3)
	a.buckets.bulkDelete.folder.key = a.buckets.files.prefix + "old/"
	a.buckets.bulkDelete.folder.count = 50
	a.buckets.assign.user = "sample-user"
	a.buckets.prefixInput.SetValue("new-folder")
	a.buckets.nameInput.SetValue("new-example-bucket")
	a.buckets.confirm.field.input.SetValue("example-bucket")
	a.buckets.open.accessCursor = 1
	a.users.detail.user = "sample-user"
	a.users.detail.known = true
	a.users.keys.known = true
	a.users.keys.items = []model.AccessKey{{AccessKeyID: "EXAMPLE_KEY_ID", Status: "Inactive", CreateDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}}
	a.users.keys.target = a.users.keys.items[0]
	a.users.keys.action = "deactivate"
	a.users.creds = newCredentials("sample-user", "EXAMPLE_KEY_ID", "sample-secret-not-a-credential")
	a.users.creds.savePath = "/example/credentials/sample-user-EXAMPLE_KEY_ID-credentials.json"
	a.users.creds.pathInput.SetValue(a.users.creds.savePath)
	var files []awsClient.BrowseItem
	for i := 0; i < 50; i++ {
		name := fmt.Sprintf("sample-%02d-資料", i)
		a.users.list.items = append(a.users.list.items, userItem{name: name, keyCount: 1, keyCountKnown: true, created: "2026-01-02"})
		a.users.detail.items = append(a.users.detail.items, model.BucketAccess{Bucket: name, Permission: model.PermRead})
		a.buckets.assign.users = append(a.buckets.assign.users, userItem{name: name, created: "2026-01-02"})
		a.buckets.open.users = append(a.buckets.open.users, bucketUserItem{username: name, permission: model.PermRead})
		files = append(files, awsClient.BrowseItem{Name: name + ".txt", Key: a.buckets.files.prefix + name + ".txt", Size: 1024})
	}
	setBrowse(&a.buckets, append(a.buckets.files.items, files...)...)
	return a
}

// setFixtureUsersMode puts a screenFixture's users screens at mode, its
// dialog holding sample answers and fifty buckets to pick from.
func setFixtureUsersMode(a *App, mode usersMode) {
	a.screen = screenUsers
	setUsersMode(&a.users, mode)
	var buckets []bucketItem
	for i := 0; i < 50; i++ {
		buckets = append(buckets, bucketItem{name: fmt.Sprintf("sample-%02d-資料", i), region: "us-west-2"})
	}
	fillUsersDialog(&a.users, buckets)
}

func assertFixtureBounds(t *testing.T, view string, width, height int) {
	t.Helper()
	if !utf8.ValidString(view) {
		t.Fatal("render contains invalid UTF-8")
	}
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		t.Fatalf("height %d exceeds %d", len(lines), height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > width {
			t.Fatalf("line %d width %d exceeds %d: %q", i, w, width, ansi.Strip(line))
		}
	}
}

func TestEveryUserScreenFitsAndShowsItsAction(t *testing.T) {
	type modeCase struct {
		mode   usersMode
		action string
	}
	cases := []modeCase{
		{usersList, "Enter open"}, {usersCreate, "New username:"}, {usersCreateBuckets, "Enter select"},
		{usersCreatePerm, "1/2/3 choose"}, {usersCreateReview, "Enter create user"}, {usersConfirmDelete, "Delete user"},
		{usersShowCreds, "Enter done"}, {usersDetail, "e edit"}, {usersDetailPickBucket, "Enter select"},
		{usersDetailPickPerm, "1/2/3 choose"}, {usersDetailConfirmRemove, "Enter remove access"}, {usersDetailReview, "Enter change access"},
		{usersKeys, "c create key"}, {usersKeyReview, "Enter deactivate key"}, {usersKeyDelete, "Enter delete key"}, {usersRefreshPolicies, "Enter refresh"},
	}
	for _, mode := range allUsersModes() {
		if !slices.ContainsFunc(cases, func(c modeCase) bool { return c.mode == mode }) {
			t.Errorf("no case for users mode %d", mode)
		}
	}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, c := range cases {
			t.Run(fmt.Sprintf("%dx%d/mode-%d", size[0], size[1], c.mode), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				setFixtureUsersMode(&a, c.mode)
				if c.mode == usersKeyDelete {
					a.users.keys.action = "delete"
					a.users.confirmField.input.SetValue("E_ID")
				}
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				if !strings.Contains(ansi.Strip(view), c.action) {
					t.Fatalf("missing action %q:\n%s", c.action, ansi.Strip(view))
				}
				if strings.Contains(view, "sample-secret-not-a-credential") {
					t.Fatal("secret must stay masked in sample captures")
				}
			})
		}
	}
}

func TestEveryBucketScreenFitsAndShowsItsAction(t *testing.T) {
	type modeCase struct {
		mode   bucketsMode
		tab    int
		action string
	}
	cases := []modeCase{
		{bucketsList, 0, "Enter open"}, {bucketsCreate, 0, "Enter continue"},
		{bucketsConfirmDeleteNonEmpty, 0, "Enter delete bucket"},
		{bucketDetail, 0, "d download"}, {bucketDetail, 1, "Enter edit"}, {bucketDetail, 2, "Tab files"},
		{bucketDetailAddFolder, 0, "Enter create folder"},
		{bucketDetailConfirm, 0, "Enter delete"}, {bucketDetailDeleteFolder, 0, "Enter delete folder"},
		{bucketDetailDeleteSelection, 0, "Enter delete"}, {bucketDetailPickUser, 0, "Enter select"},
		{bucketDetailPickPerm, 0, "1/2/3 choose"}, {bucketDetailConfirmRemoveUser, 1, "Enter remove access"},
		{bucketsOpenByName, 0, "Enter open"},
	}
	for _, mode := range allBucketModes() {
		if !slices.ContainsFunc(cases, func(c modeCase) bool { return c.mode == mode }) {
			t.Errorf("no case for bucket mode %d", mode)
		}
	}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, c := range cases {
			t.Run(fmt.Sprintf("%dx%d/mode-%d/tab-%d", size[0], size[1], c.mode, c.tab), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				enterMode(&a.buckets, c.mode)
				goToTab(&a.buckets, c.tab)
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				if !strings.Contains(ansi.Strip(view), c.action) {
					t.Fatalf("missing action %q:\n%s", c.action, ansi.Strip(view))
				}
			})
		}
	}
}

func TestCredentialDialogStatesKeepTheirActionsVisible(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, state := range []string{"save", "unsaved-exit", "copy-failed", "saved", "revealed"} {
			t.Run(fmt.Sprintf("%dx%d/%s", size[0], size[1], state), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				a.screen = screenUsers
				setUsersMode(&a.users, usersShowCreds)
				action := "Enter done"
				switch state {
				case "save":
					a.users.creds.editingPath = true
					action = "Enter save"
				case "unsaved-exit":
					a.users.creds.confirmExit = true
					action = "a close, I saved it"
				case "copy-failed":
					a.users.creds.saveErr = plainError("Copy failed. No clipboard is available.")
					a.users.creds.message = "The secret remains available. Press c to retry."
				case "saved":
					a.users.creds.saved = true
				case "revealed":
					a.users.creds.revealed = true
				}
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				if !strings.Contains(ansi.Strip(view), action) {
					t.Fatalf("missing credential action %q:\n%s", action, ansi.Strip(view))
				}
			})
		}
	}
}

func TestUserAndBucketListsKeepPagedFocusVisible(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, kind := range []string{"users", "user-access", "create-bucket-picker", "add-bucket-picker", "bucket-user-picker", "files", "buckets"} {
			t.Run(fmt.Sprintf("%dx%d/%s", size[0], size[1], kind), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				a.screen = screenUsers
				switch kind {
				case "users":
					setFixtureUsersMode(&a, usersList)
				case "user-access":
					setFixtureUsersMode(&a, usersDetail)
				case "create-bucket-picker":
					setFixtureUsersMode(&a, usersCreateBuckets)
				case "add-bucket-picker":
					setFixtureUsersMode(&a, usersDetailPickBucket)
				case "bucket-user-picker":
					a.screen = screenBuckets
					a.buckets.mode = bucketDetailPickUser
				case "files":
					a.screen = screenBuckets
					openListed(&a.buckets)
				case "buckets":
					a.screen = screenBuckets
					var buckets []bucketItem
					for i := 0; i < 50; i++ {
						buckets = append(buckets, bucketItem{name: fmt.Sprintf("sample-%02d-資料", i), region: "us-west-2"})
					}
					setBuckets(&a.buckets, buckets...)
				}
				for i := 0; i < 50; i++ {
					step(&a, key("pgdown"))
				}
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				if !strings.Contains(ansi.Strip(view), "sample-49-資料") {
					t.Fatalf("paged focused entry is hidden:\n%s", ansi.Strip(view))
				}
			})
		}
	}
}

func TestPickerURLAndShareScreensKeepActionsVisible(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		t.Run(fmt.Sprintf("%dx%d/local-picker", size[0], size[1]), func(t *testing.T) {
			a := screenFixture(size[0], size[1])
			openListed(&a.buckets)
			fp := filePickerModel{path: "/example/資料/" + strings.Repeat("long-folder/", 3), width: size[0], height: size[1] - 7}
			for i := 0; i < 50; i++ {
				fp.items = append(fp.items, localFileItem{name: fmt.Sprintf("local-%02d-資料.txt", i), size: 1024})
			}
			fp.allItems = append([]localFileItem(nil), fp.items...)
			for i := 0; i < 50; i++ {
				fp, _, _ = fp.update(key("pgdown"))
			}
			openPicker(&a.buckets, fp)
			view := a.View()
			assertFixtureBounds(t, view, size[0], size[1])
			plain := ansi.Strip(view)
			if !strings.Contains(plain, "local-49-資料.txt") || !strings.Contains(plain, "select/open") {
				t.Fatalf("picker lost focus or action:\n%s", plain)
			}
		})
		for _, phase := range []urlUploadPhase{urlUploadPhaseInput, urlUploadPhaseResolve, urlUploadPhaseReview, urlUploadPhaseProgress} {
			t.Run(fmt.Sprintf("%dx%d/url-%d", size[0], size[1], phase), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				openListed(&a.buckets)
				m := newURLUpload(nil, "example-bucket", "us-west-2", a.buckets.files.prefix)
				m.width = size[0]
				m.phase = phase
				m.resolved = httpcopy.Resolved{Key: "sample.txt", BytesTotal: 1024}
				a.buckets.popup = &m
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				// The review steps back with Esc; the other phases cancel.
				if !strings.Contains(strings.ToLower(ansi.Strip(view)), "esc cancel") && !strings.Contains(ansi.Strip(view), "Esc back") {
					t.Fatalf("URL screen has no cancel action:\n%s", ansi.Strip(view))
				}
			})
		}
		for _, stage := range []shareStage{shareChoose, shareCustom, shareReview, sharePreparing, shareShorter, shareGenerating, shareResult, shareLink} {
			t.Run(fmt.Sprintf("%dx%d/share-%d", size[0], size[1], stage), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				openListed(&a.buckets)
				m := newShare(nil, "example-bucket", a.buckets.files.prefix+"sample.txt", "us-west-2")
				m.stage = stage
				m.choice = 3
				m.plan = &awsClient.PresignedDownloadPlan{AvailableDuration: 30 * time.Minute, KnownCredentialExpiry: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
				m.result = awsClient.PresignedDownload{URL: strings.Repeat("EXAMPLE_LINK_TEXT_", 50), EffectiveDuration: time.Hour, ExpiresAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
				a.buckets.popup = &m
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				plain := ansi.Strip(view)
				if !strings.Contains(plain, "Esc ") {
					t.Fatalf("share screen has no exit action:\n%s", plain)
				}
				if stage == shareChoose && !strings.Contains(plain, "▸ Custom") {
					t.Fatalf("selected duration is hidden:\n%s", plain)
				}
			})
		}
	}
}

func TestUserLoadFinishesAfterSwitchingToBuckets(t *testing.T) {
	a := NewApp(&awsClient.Client{IAM: &fakeIAM{users: []string{"sample-user"}}})
	cmd := step(&a, key("U"))
	if cmd == nil || a.users.list.load == 0 {
		t.Fatal("opening users must retain the new request identity")
	}
	step(&a, key("b"))
	step(&a, cmd())
	if a.screen != screenBuckets || len(a.users.list.items) != 1 || a.users.list.items[0].name != "sample-user" || a.users.list.loading {
		t.Fatal("inactive user result was lost or reopened its screen")
	}
}
