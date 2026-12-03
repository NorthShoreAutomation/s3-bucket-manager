package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/model"
)

func TestMiddleTruncateKeepsTheExtension(t *testing.T) {
	got := middleTruncate("ACME quarterly reconciliation export FINAL.xlsx", 24)
	if ansi.StringWidth(got) != 24 || !strings.HasSuffix(got, ".xlsx") || !strings.Contains(got, "…") || !strings.HasPrefix(got, "ACME") {
		t.Fatalf("middleTruncate = %q", got)
	}
	if got := middleTruncate("short.txt", 24); got != "short.txt" {
		t.Fatalf("short names stay whole, got %q", got)
	}
	if got := middleTruncate("資料資料資料資料資料資料.txt", 12); ansi.StringWidth(got) > 12 {
		t.Fatalf("wide glyphs overflow: %q", got)
	}
}

func TestFitHintsKeepsPriorityAndTheLastHint(t *testing.T) {
	hints := []keyHint{{"d", "download"}, {"u", "upload"}, {"s", "share"}, {"x", "delete"}, {"?", "commands"}}
	got := plainHints(fitHints(hints, 40, true))
	if got != "d download · u upload · ? commands" {
		t.Fatalf("fitHints = %q", got)
	}
}

func TestTopBarDoesNotRepeatTheBucket(t *testing.T) {
	a := layoutApp(100, 30)
	bar := strings.Split(ansi.Strip(a.View()), "\n")[0]
	if !strings.HasPrefix(bar, "s3m") || strings.Contains(bar, "demo-media-archive") || strings.Contains(bar, "us-west-2") || !strings.Contains(bar, "demo-uploader") || !strings.HasSuffix(bar, "profile dev-profile") {
		t.Fatalf("top bar = %q", bar)
	}
	if strings.Contains(bar, "us-east-1") || strings.Contains(bar, "Account") || strings.Contains(bar, "Access:") {
		t.Fatalf("top bar = %q", bar)
	}
	// The region is in the Info panel and the Details tab instead.
	wide := layoutApp(160, 45)
	if !strings.Contains(ansi.Strip(wide.View()), "us-west-2") {
		t.Fatal("the Info panel lost the region")
	}
	wide.buckets.detailTab = 2
	if !strings.Contains(ansi.Strip(wide.View()), "us-west-2") {
		t.Fatal("Details lost the region")
	}
}

func TestTopBarProfileSuffixOnlyWhenItDiffers(t *testing.T) {
	if bar := ansi.Strip(topBarLine(false, "example-user-01", accessSummary{}, "default", 100)); !strings.HasSuffix(bar, "example-user-01 · profile default") {
		t.Fatalf("bar = %q", bar)
	}
	if bar := ansi.Strip(topBarLine(false, "alice", accessSummary{label: "Read"}, "alice", 100)); !strings.HasSuffix(bar, "alice · Read") {
		t.Fatalf("bar = %q", bar)
	}
}

func TestTopBarColoursWithoutChangingTheWords(t *testing.T) {
	plain := ansi.Strip(topBarLine(true, "alice", accessSummary{label: "Read", tone: toneReadOnly}, "work", 80))
	withColorProfile(t, termenv.TrueColor)
	styled := topBarLine(true, "alice", accessSummary{label: "Read", tone: toneReadOnly}, "work", 80)
	if ansi.Strip(styled) != plain {
		t.Fatalf("colour changed the text: %q vs %q", ansi.Strip(styled), plain)
	}
	for _, want := range []string{topBarBrandStyle.Render("s3m"), dimStyle.Render("dev"), strongStyle.Render("alice"), summaryStyle(toneReadOnly).Render("Read"), dimStyle.Render(" · "), dimStyle.Render("profile work")} {
		if !strings.Contains(styled, want) {
			t.Fatalf("top bar missing %q: %q", want, styled)
		}
	}
	if strongStyle.Render("x") == summaryStyle(toneReadOnly).Render("x") || summaryStyle(toneGood).Render("x") == summaryStyle(toneWarn).Render("x") {
		t.Fatal("the level is not styled apart from the identity")
	}
}

func TestDevTagOnlyForDevBuilds(t *testing.T) {
	for version, dev := range map[string]bool{"dev": true, "v1.4.0": false, "v1.4.0-dev": true, "v1.3.0-12-g1a2b3c4": true, "v1.4.0-dirty": true, "v1.4.0-rc.1": false} {
		if isDevVersion(version) != dev {
			t.Errorf("isDevVersion(%q) = %v", version, !dev)
		}
	}
	if bar := ansi.Strip(topBarLine(false, "alice", accessSummary{}, "alice", 60)); strings.Contains(bar, "dev") {
		t.Fatalf("release bar = %q", bar)
	}
	if bar := ansi.Strip(topBarLine(true, "alice", accessSummary{}, "alice", 60)); !strings.HasPrefix(bar, "s3m dev ") {
		t.Fatalf("dev bar = %q", bar)
	}
}

func TestCallerIdentityName(t *testing.T) {
	for arn, want := range map[string]string{
		"arn:aws:iam::111122223333:user/team/alice":                 "alice",
		"arn:aws:sts::111122223333:assumed-role/Admin/session-name": "Admin",
		"arn:aws:sts::111122223333:federated-user/bob":              "bob",
		"arn:aws:iam::111122223333:root":                            "root",
		"arn:aws:iam::111122223333:user/evil\x1b[2J":                `evil\x1b[2J`, // shown as a visible escape
		"": "",
	} {
		if got := callerIdentityName(arn); got != want {
			t.Errorf("callerIdentityName(%q) = %q, want %q", arn, got, want)
		}
	}
}

func TestQuestionMarkOpensCommandsAndEnterRunsTheAction(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("m"))
	if a.commands != nil {
		t.Fatal("m must do nothing")
	}
	step(&a, key("?"))
	if a.commands == nil || a.commands.screen != screenIDFiles {
		t.Fatal("? did not open the Files commands")
	}
	plain := ansi.Strip(a.View())
	for _, want := range []string{"Commands — Files", "TRANSFER", "Download", "NAVIGATION", "Enter run"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("commands panel lacks %q:\n%s", want, plain)
		}
	}
	for a.commands.items[a.commands.cursor].key != "u" {
		step(&a, key("down"))
	}
	step(&a, key("enter"))
	if a.commands != nil || !a.buckets.uploadChooser {
		t.Fatal("Enter did not run the highlighted upload action")
	}
	step(&a, key("esc"))
	step(&a, key("?"))
	step(&a, key("esc"))
	if a.commands != nil {
		t.Fatal("Esc did not close the commands panel")
	}
}

func TestEnterOnAFileOpensTheFilePanel(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("enter"))
	if a.buckets.filePanel == nil || a.buckets.filePanel.Name != "2026-11-2_ACM_v1.zip" {
		t.Fatal("Enter on a file did not open its panel")
	}
	plain := ansi.Strip(a.View())
	for _, want := range []string{"54.1 MiB", "2026-11-02 13:28", "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip", "d download", "Esc close"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("file panel lacks %q:\n%s", want, plain)
		}
	}
	copied := ""
	a.buckets.copyText = func(s string) error { copied = s; return nil }
	step(&a, key("i"))
	if copied != "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip" {
		t.Fatalf("i copied %q", copied)
	}
	step(&a, key("q"))
	if a.buckets.filePanel != nil {
		t.Fatal("q closes the file panel without quitting")
	}
	step(&a, key("enter"))
	step(&a, key("x"))
	if a.buckets.filePanel != nil || a.buckets.mode != bucketDetailConfirm {
		t.Fatalf("x in the file panel did not reach the delete confirmation: mode=%v", a.buckets.mode)
	}
}

func TestFilesKeymap(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("g"))
	a.listProfiles = func() ([]string, error) { return nil, nil }
	step(&a, key("p"))
	if a.buckets.transferReview != nil || a.buckets.showFilePicker || a.buckets.uploadChooser {
		t.Fatal("old download and upload keys must not transfer")
	}
	if a.profiles == nil {
		t.Fatal("p is Switch profile now")
	}
	step(&a, key("esc"))
	step(&a, key("d"))
	if a.buckets.transferReview == nil || a.buckets.transferReview.upload {
		t.Fatal("d did not start a download")
	}
	a = layoutApp(100, 30)
	step(&a, key("u"))
	step(&a, key("tab"))
	if !a.buckets.uploadChooser || a.buckets.uploadChoice != 1 {
		t.Fatal("u did not open the upload chooser or Tab did not switch")
	}
	step(&a, key("enter"))
	if a.buckets.uploadChooser || a.buckets.urlUpload == nil {
		t.Fatal("choosing From a URL did not open the URL upload")
	}
	a = layoutApp(100, 30)
	step(&a, key("x"))
	if a.buckets.mode != bucketDetailConfirm {
		t.Fatalf("x did not start a delete confirmation: mode=%v", a.buckets.mode)
	}
	a = layoutApp(100, 30)
	step(&a, key("U"))
	if a.screen != screenUsers {
		t.Fatal("U did not open managed users")
	}
}

func TestOpenBucketByName(t *testing.T) {
	a := layoutApp(100, 30)
	a.screen = screenBuckets
	a.buckets.mode = bucketsList
	setBuckets(&a.buckets)
	a.buckets.errs.clear(bucketErrorKinds...)
	step(&a, key("o"))
	if a.buckets.mode != bucketsOpenByName {
		t.Fatal("o did not open the dialog")
	}
	typeText(&a, "s3://typed-bucket/some/path")
	cmd := step(&a, key("enter"))
	if cmd == nil || !a.buckets.openResolving {
		t.Fatal("Enter did not start resolving the bucket")
	}
	step(&a, bucketOpenResolvedMsg{name: "typed-bucket", region: "eu-west-1", request: uint64(a.buckets.openLoad)})
	if a.buckets.mode != bucketDetail || a.buckets.currentBucketName() != "typed-bucket" || a.buckets.items[a.buckets.list.cursor].region != "eu-west-1" {
		t.Fatalf("bucket not opened: mode=%v name=%q", a.buckets.mode, a.buckets.currentBucketName())
	}
	// The panel's path line says where; the top bar does not repeat it.
	view := ansi.Strip(a.View())
	if bar := strings.Split(view, "\n")[0]; strings.Contains(bar, "typed-bucket") || !strings.Contains(view, "s3://typed-bucket") {
		t.Fatalf("location:\n%s", view)
	}
}

func TestAccessHintsFollowWhatIsReadable(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("tab"))
	last := lastLine(a.View())
	for _, hidden := range []string{"Enter edit", "a add user", "x remove"} {
		if strings.Contains(last, hidden) {
			t.Fatalf("Access offers %q with an unreadable policy and IAM denied: %q", hidden, last)
		}
	}
	a.buckets.items[0].policyKnown = true
	a.buckets.errs.clear(errUsers)
	a.buckets.bucketUsers = []bucketUserItem{{"demo-uploader", model.PermRead}}
	last = lastLine(a.View())
	for _, want := range []string{"Enter edit", "a add user", "? commands"} {
		if !strings.Contains(last, want) {
			t.Fatalf("Access hints lack %q: %q", want, last)
		}
	}
	// x removes a user, so it is hinted only on a user row.
	if strings.Contains(last, "x remove") {
		t.Fatalf("Access offers x remove on the bucket row: %q", last)
	}
	// The cursor moves through the bucket, the folders, then the users.
	a.buckets.prefixes = []prefixItem{{prefix: "clients/"}}
	step(&a, key("down"))
	if a.buckets.cursorSection() != sectionPrefixes {
		t.Fatalf("down from Bucket went to %s", a.buckets.cursorSection())
	}
	if last = lastLine(a.View()); strings.Contains(last, "x remove") {
		t.Fatalf("Access offers x remove on a folder row: %q", last)
	}
	step(&a, key("down"))
	if a.buckets.cursorSection() != sectionUsers {
		t.Fatalf("down from the last folder went to %s", a.buckets.cursorSection())
	}
	if last = lastLine(a.View()); !strings.Contains(last, "x remove") {
		t.Fatalf("Access lacks x remove on a user row: %q", last)
	}
	step(&a, key("x"))
	if a.buckets.mode != bucketDetailConfirmRemoveUser {
		t.Fatal("x did not start removing the user")
	}
	// Readable, then the record learns IAM and public changes are denied.
	a = sceneApp(t, "access-readable-users", 160, 30)
	if last = lastLine(a.View()); !strings.Contains(last, "a add user") {
		t.Fatalf("readable Access at 160 lacks the user hints: %q", last)
	}
	a.access.record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
	a.access.record("demo-media-archive", "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	last = lastLine(a.View())
	for _, hidden := range []string{"a add user", "x remove", "Enter edit"} {
		if strings.Contains(last, hidden) {
			t.Fatalf("Access offers %q with users and public changes denied: %q", hidden, last)
		}
	}
}

func TestUsersKeymap(t *testing.T) {
	m := newUsersModel(nil)
	m.loading = false
	m.items = []userItem{{name: "alice"}, {name: "bob"}}
	m, _ = m.update(key("k"))
	if m.mode != usersList || m.list.cursor != 1 {
		t.Fatal("k must move up (wrapping), not open access keys")
	}
	m.list.cursor = 0
	m, _ = m.update(key("K"))
	if m.mode != usersKeys || m.detailUser != "alice" {
		t.Fatal("K did not open access keys")
	}
	m.keyLoading = false
	m.keyListKnown = true
	m.keys = []model.AccessKey{{AccessKeyID: "key-1", Status: "Active"}}
	m, _ = m.update(key("t"))
	if m.mode != usersKeyReview || m.keyAction != "deactivate" {
		t.Fatalf("t on an active key: mode=%v action=%q", m.mode, m.keyAction)
	}
	m.mode = usersKeys
	m.keys[0].Status = "Inactive"
	m, _ = m.update(key("t"))
	if m.keyAction != "activate" {
		t.Fatalf("t on an inactive key: action=%q", m.keyAction)
	}
	m = newUsersModel(nil)
	m.loading = false
	m.items = []userItem{{name: "alice"}}
	m, _ = m.update(key("d"))
	if m.mode != usersList {
		t.Fatal("d must no longer delete a user")
	}
	m, _ = m.update(key("x"))
	if m.mode != usersConfirmDelete {
		t.Fatal("x did not start deleting the user")
	}
}

func TestUsersAssignOpensPickerAfterAccessLoads(t *testing.T) {
	m := newUsersModel(nil)
	m.loading = false
	m.items = []userItem{{name: "alice"}}
	m, cmd := m.update(key("a"))
	if cmd == nil || m.mode != usersDetail || !m.assignAfterLoad {
		t.Fatal("a did not load the user's access first")
	}
	m, _ = m.update(usersResultMsg{id: uint64(m.accessLoad), kind: "access", username: "alice", access: []model.BucketAccess{{Bucket: "b", Permission: model.PermRead}}})
	if m.mode != usersDetailPickBucket || m.pendingAction != "add" {
		t.Fatalf("picker did not open after access loaded: mode=%v", m.mode)
	}
}

// Sizes divide by 1024, so they carry the binary (IEC) unit names.
func TestFormatSizeNamesBinaryUnits(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KiB"},
		{54 * 1024 * 1024, "54.0 MiB"},
		{3 << 30, "3.0 GiB"},
		{2 << 40, "2.0 TiB"},
	} {
		if got := formatSize(c.bytes); got != c.want {
			t.Errorf("formatSize(%d) = %q, want %q", c.bytes, got, c.want)
		}
	}
}
