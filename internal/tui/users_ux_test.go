package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestUserRefreshDoesNotCreateKey(t *testing.T) {
	service := &fakeIAM{}
	m := newUsersModel(&awsClient.Client{IAM: service})
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}}
	updated, cmd := m.update(key("r"))
	if cmd == nil || !updated.list.loading {
		t.Fatal("refresh must load users")
	}
	if strings.Contains(updated.view(), "Rotate") {
		t.Fatal("refresh must not advertise key creation")
	}
	updated, _ = updated.update(cmd())
	if created, _ := service.counts(); updated.list.loading || created != 0 {
		t.Fatal("refresh created a credential or failed to complete")
	}
}

func TestUserSlashFilterKeepsShortcutCharactersAndClears(t *testing.T) {
	m := newUsersModel(nil)
	m.list.loading = false
	m.list.items = []userItem{{name: "s3m-alice"}, {name: "UPPER-qr"}, {name: "other"}}
	m, _ = m.update(key("/"))
	m, _ = m.update(key("q"))
	m, _ = m.update(key("r"))
	if !m.ownsInput() || len(m.list.indices()) != 1 || m.list.items[m.list.indices()[0]].name != "UPPER-qr" {
		t.Fatal("filter must apply each character without taking shortcuts")
	}
	m, _ = m.update(key("esc"))
	if m.list.filter.active || m.list.filter.query != "" || len(m.list.indices()) != 3 {
		t.Fatal("Escape must clear and restore the list")
	}
}

func TestUserFilterMatchesBucketPickerNames(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersCreateBuckets)
	setPickerBuckets(&m, []bucketItem{{name: "one"}, {name: "MEDIA-assets"}}...)
	m, _ = m.update(key("/"))
	m, _ = m.update(key("media"))
	m, _ = m.update(key("enter"))
	m, _ = m.update(key("enter"))
	if usersModeOf(m) != usersCreatePerm || draftOf(m).bucket != "MEDIA-assets" {
		t.Fatal("filtered picker must select the original matching bucket")
	}
}

func TestPermissionFailureKeepsConfirmedStateAndRetry(t *testing.T) {
	service := &fakeIAM{putErr: errors.New("denied")}
	m := newUsersModel(&awsClient.Client{IAM: service})
	setUsersMode(&m, usersDetail)
	m.detail.user = "alice"
	m.detail.items = []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}
	m, _ = m.update(key("enter"))
	m, _ = m.update(key("3"))
	if len(service.putUsers()) != 0 || m.detail.items[0].Permission != model.PermRead {
		t.Fatal("permission choice mutated service or confirmed state")
	}
	// Changing an existing grant needs "yes".
	if _, cmd := m.update(key("enter")); cmd != nil {
		t.Fatal("Enter changed access without yes")
	}
	m.confirmField.input.SetValue("yes")
	m, cmd := m.update(key("enter"))
	m, _ = m.update(cmd())
	if len(service.putUsers()) != 1 || m.detail.items[0].Permission != model.PermRead || m.detailErr() == nil || m.mutation.running {
		t.Fatal("failed apply must retain old access and allow retry")
	}
	if _, cmd = m.update(key("enter")); cmd == nil {
		t.Fatal("Apply must allow a deliberate retry")
	}
}

func TestUserListScrollsToLastEntry(t *testing.T) {
	m := newUsersModel(nil)
	m.list.loading = false
	m.height = 15
	m.width = 60
	for i := 0; i < 50; i++ {
		m.list.items = append(m.list.items, userItem{name: fmt.Sprintf("user-%02d", i)})
	}
	m.list.cursor = 49
	view := m.view()
	if !strings.Contains(view, "▸ user-49") || strings.Contains(view, "user-00") {
		t.Fatal("viewport must show the focused final entry")
	}
	if len(strings.Split(view, "\n")) > 15 {
		t.Fatal("user list exceeds available height")
	}
}

func TestCredentialCopyFailureKeepsSecretForRetry(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersShowCreds)
	m.creds = newCredentials("alice", "key", "secret")
	calls := 0
	m.creds.copyText = func(string) error {
		calls++
		if calls == 1 {
			return errors.New("no clipboard")
		}
		return nil
	}
	m, _ = m.update(key("c"))
	if m.creds.secretKey != "secret" || shownLine(m.creds.saveErr) == "" {
		t.Fatal("failed copy lost access to secret")
	}
	m, _ = m.update(key("c"))
	if calls != 2 || shownLine(m.creds.saveErr) != "" || m.creds.secretKey != "secret" {
		t.Fatal("retry must reuse the same secret")
	}
}

func TestCredentialDoneClearsSecretAfterAcknowledgement(t *testing.T) {
	m := newUsersModel(&awsClient.Client{IAM: &fakeIAM{}})
	setUsersMode(&m, usersShowCreds)
	m.creds = newCredentials("alice", "key", "secret")
	m, _ = m.update(key("enter"))
	if !m.creds.confirmExit {
		t.Fatal("unsaved exit must require acknowledgement")
	}
	m, _ = m.update(key("a"))
	if usersModeOf(m) != usersList || m.creds.secretKey != "" || m.creds.accessKeyID != "" {
		t.Fatal("leaving credentials must clear display data")
	}
}

func TestKeyCreationDisabledWhenMetadataUnknown(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersKeys)
	m.detail.user = "alice"
	m.keys.loading = false
	m, _ = m.update(key("c"))
	if usersModeOf(m) != usersKeys {
		t.Fatal("unknown key count must not present creation as available")
	}
}

func TestUserKeyReviewKeepsActionsVisibleAndScrolls(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersKeyReview)
	m.detail.user = "alice"
	editKeyChange(&m, func(c *keyChange) { c.action = keyCreate })
	m.width = 60
	m.height = 12
	view := m.view()
	if !strings.Contains(view, "Enter create key") || len(strings.Split(view, "\n")) > 12 {
		t.Fatal("compact key review must retain its action footer")
	}
	m, _ = m.update(key("pgdown"))
	if !strings.Contains(m.view(), "Verify applications") {
		t.Fatal("long key review must allow scrolling to recovery guidance")
	}
}

func TestUserResultIgnoresOlderRequestAndOtherUsername(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersDetail)
	m.detail.user = "alice"
	m.detail.load = 2
	m.detail.loading = true
	m.detail.items = []model.BucketAccess{{Bucket: "confirmed", Permission: model.PermRead}}
	for _, result := range []usersResultMsg{
		{id: 1, kind: "access", username: "alice", access: []model.BucketAccess{{Bucket: "stale"}}},
		{id: 2, kind: "access", username: "bob", access: []model.BucketAccess{{Bucket: "wrong"}}},
	} {
		m, _ = m.update(result)
	}
	if !m.detail.loading || len(m.detail.items) != 1 || m.detail.items[0].Bucket != "confirmed" {
		t.Fatal("stale results must not clear a newer load or replace its data")
	}
}

func TestKeyDeletionRequiresInactiveKeyAndTypedID(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersKeys)
	m.detail.user = "alice"
	m.keys.known = true
	m.keys.items = []model.AccessKey{{AccessKeyID: "active", Status: "Active"}}
	m, cmd := m.update(key("x"))
	if cmd != nil || usersModeOf(m) != usersKeys {
		t.Fatal("active key deletion must be rejected")
	}
	m.keys.items[0].Status = "Inactive"
	m, _ = m.update(key("x"))
	if usersModeOf(m) != usersKeyDelete {
		t.Fatal("inactive key requires a separate confirmation")
	}
	m, cmd = m.update(key("enter"))
	if cmd != nil || m.mutation.running {
		t.Fatal("empty typed confirmation must not delete")
	}
	m.confirmField.input.SetValue("wrong")
	m, cmd = m.update(key("enter"))
	if cmd != nil {
		t.Fatal("wrong key ID must not delete")
	}
	m.confirmField.input.SetValue("TIVE")
	if _, cmd = m.update(key("enter")); cmd != nil {
		t.Fatal("the key ID's end is case-sensitive")
	}
	// Deletion can't be undone: type the key ID's last 4 characters.
	m.confirmField.input.SetValue("tive")
	_, cmd = m.update(key("enter"))
	if cmd == nil {
		t.Fatal("matching key ID must allow explicit deletion")
	}
}

func TestUnavailableUserPolicyCannotBeOverwritten(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersDetail)
	m.detail.user = "alice"
	m.detail.load = 1
	m, _ = m.update(usersResultMsg{id: 1, kind: "access", username: "alice", err: errors.New("denied")})
	m, cmd := m.update(key("a"))
	if cmd != nil || usersModeOf(m) != usersDetail {
		t.Fatal("unknown existing permissions must not be replaced through Add")
	}
	if strings.Contains(m.view(), "No matching bucket access") {
		t.Fatal("unavailable permissions must not be reported as no access")
	}
}

func TestUserMutationCancellationWaitsForResult(t *testing.T) {
	service := &fakeIAM{putFunc: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	m := newUsersModel(&awsClient.Client{IAM: service})
	setUsersMode(&m, usersDetailReview)
	m.detail.user = "alice"
	m.detail.items = []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}
	editUsersDraft(&m, func(d *usersDraft) {
		d.access = []model.BucketAccess{{Bucket: "files", Permission: model.PermReadWrite}}
	})
	m.confirmField.input.SetValue("yes") // changing a grant needs yes
	m, cmd := m.update(key("enter"))
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	m, _ = m.update(key("esc"))
	if !m.mutation.running || usersModeOf(m) != usersDetailReview || !strings.Contains(m.view(), "Cancelling") {
		t.Fatal("cancel must wait for the worker without leaving its review")
	}
	select {
	case msg := <-result:
		m, _ = m.update(msg)
	case <-time.After(time.Second):
		t.Fatal("worker context was not cancelled")
	}
	if m.mutation.running || m.detail.items[0].Permission != model.PermRead {
		t.Fatal("cancelled apply must keep the confirmed permission")
	}
}

func TestUserCancellationRetainsSecretProducedBeforeCompletion(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersKeyReview)
	m.mutation.running = true
	m.mutation.id = 1
	m, _ = m.update(key("ctrl+c"))
	m, _ = m.update(usersResultMsg{id: 1, kind: "new-key", username: "alice", key: &model.AccessKey{AccessKeyID: "example", SecretAccessKey: "preserve-this-secret"}, err: context.Canceled})
	if usersModeOf(m) != usersShowCreds || m.creds.secretKey != "preserve-this-secret" {
		t.Fatal("cancellation must not discard a key that was created")
	}
}

func TestKeyDeletionRechecksInactiveStatusBeforeDelete(t *testing.T) {
	service := &fakeIAM{keys: []iamtypes.AccessKeyMetadata{{AccessKeyId: awssdk.String("selected"), Status: iamtypes.StatusTypeActive}}}
	m := newUsersModel(&awsClient.Client{IAM: service})
	setUsersMode(&m, usersKeyDelete)
	m.detail.user = "alice"
	editKeyChange(&m, func(c *keyChange) {
		c.action, c.target = keyDelete, model.AccessKey{AccessKeyID: "selected", Status: "Inactive"}
	})
	m.confirmField.input.SetValue("cted")
	m, cmd := m.update(key("enter"))
	m, _ = m.update(cmd())
	if _, deleted := service.counts(); deleted != 0 || m.detailErr() == nil {
		t.Fatal("a key reactivated after review must not be deleted")
	}
}

func TestPermissionEnterDoesNotMutateConfirmedAccess(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersDetail)
	m.detail.user = "alice"
	m.detail.items = []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}
	updated, cmd := m.update(key("enter"))
	if cmd != nil {
		t.Fatal("opening permission choices must not submit a service mutation")
	}
	if updated.detail.items[0].Permission != model.PermRead {
		t.Fatal("confirmed permission changed before apply")
	}
}

func TestCreateUserPermissionRequiresReview(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersCreatePerm)
	editUsersDraft(&m, func(d *usersDraft) { d.bucket, d.name = "files", "alice" })
	updated, cmd := m.update(key("2"))
	if cmd != nil {
		t.Fatal("choosing permission must review before creating user")
	}
	if !strings.Contains(updated.view(), "Review") {
		t.Fatal("expected explicit review screen")
	}
}

func TestCredentialsMaskedUntilReveal(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersShowCreds)
	m.creds = credentialsModel{username: "alice", accessKeyID: "AKIA123", secretKey: "never-show-by-default"}
	if strings.Contains(m.viewCredentials(), m.creds.secretKey) {
		t.Fatal("secret shown without reveal")
	}
	updated, _ := m.update(key("esc"))
	if usersModeOf(updated) != usersShowCreds {
		t.Fatal("unsaved secret must require acknowledgement before leaving")
	}
}

func TestCredentialSaveNeverOverwrites(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := saveCredentialsToFile("alice", "AKIA123", "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = saveCredentialsToFile("alice", "AKIA123", "second"); err == nil {
		t.Fatal("expected existing destination to be preserved")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "first") || strings.Contains(string(data), "second") {
		t.Fatal("existing credential file changed")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %o", info.Mode().Perm())
	}
}

// A failed save or copy of new credentials keeps the error, so the details
// key shows it in full.
func TestCredentialSaveAndCopyFailuresHaveDetails(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersShowCreds)
	m.creds = newCredentials("alice", "key", "secret")
	m.creds.copyText = func(string) error { return errors.New("no clipboard available") }
	m, _ = m.update(key("c"))
	if m.visibleError() == nil {
		t.Fatal("copy failure has no details")
	}
	m, _ = m.update(key("!"))
	if m.errView == nil {
		t.Fatal("! did not open the copy failure's details")
	}
	m, _ = m.update(key("esc"))

	existing := t.TempDir() + "/taken.json"
	if err := os.WriteFile(existing, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ = m.update(key("s"))
	m.creds.pathInput.SetValue(existing)
	m, _ = m.update(key("enter"))
	if m.creds.saved || m.visibleError() == nil {
		t.Fatalf("save failure has no details (saved %v)", m.creds.saved)
	}
	m, _ = m.update(key("ctrl+o"))
	if m.errView == nil {
		t.Fatal("ctrl+o did not open the save failure's details")
	}
}

// A failed delete stays an error, with details, when the list reloads.
func TestUserActionErrorSurvivesAListReload(t *testing.T) {
	m := newUsersModel(nil)
	m.setMessageError("", errors.New("delete refused"))
	m, _ = m.update(usersResultMsg{id: m.list.load.next(), kind: resultList, items: []userItem{{name: "alice"}}})
	if m.visibleError() == nil || !strings.Contains(m.messageStatus(), "delete refused") {
		t.Fatalf("action error lost on reload: %q", m.messageStatus())
	}
	m.setListLineError(errUserList, "Could not load users: ", errors.New("throttled"))
	m, _ = m.update(usersResultMsg{id: m.list.load.next(), kind: resultList, items: []userItem{{name: "alice"}}})
	if m.visibleError() != nil || m.messageStatus() != "" {
		t.Fatalf("list error kept after a good reload: %q", m.messageStatus())
	}
}

// An access result for another user, even from the current request, does
// not replace the open user's access.
func TestUsersIgnoreStaleUserAccessResult(t *testing.T) {
	m := usersModel{detail: userAccess{user: "bob", loading: true}}
	setUsersMode(&m, usersDetail)
	m, _ = m.update(usersResultMsg{id: m.detail.load.next(), kind: resultAccess, username: "alice",
		access: []model.BucketAccess{{Bucket: "bucket-a", Permission: model.PermRead}}})
	if !m.detail.loading || len(m.detail.items) != 0 {
		t.Fatalf("stale access result applied: loading=%v access=%#v", m.detail.loading, m.detail.items)
	}
}

// The new-user picker lists every bucket; only a user's add-bucket picker
// hides the buckets they already have.
func TestCreateBucketPickerDoesNotUseDetailAccessFilter(t *testing.T) {
	m := usersModel{detail: userAccess{items: []model.BucketAccess{{Bucket: "bucket-a", Permission: model.PermRead}}}}
	setUsersMode(&m, usersCreateBuckets)
	id := newRequestID()
	setPickerRequest(&m, id)
	m, _ = m.update(usersResultMsg{id: id, kind: resultBuckets,
		buckets: []bucketItem{{name: "bucket-a"}, {name: "bucket-b"}}})
	if pickerBusy(m) || len(pickerBuckets(m)) != 2 {
		t.Fatalf("create picker: loading=%v buckets=%#v", pickerBusy(m), pickerBuckets(m))
	}
}

// The revealed secret is read by eye when no clipboard works, so it shows
// whole at narrow widths: wrapped under its label, never cut short.
// Review: #102 comment 4785344752.
func TestRevealedSecretShowsWholeAtNarrowWidths(t *testing.T) {
	const secret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	for _, width := range []int{64, 60, 50} {
		m := newUsersModel(nil)
		m.width, m.height = width, 30
		m.mode = usersShowCreds
		m.creds = credentialsModel{username: "alice", accessKeyID: "EXAMPLEKEYID0001", secretKey: secret, revealed: true}
		view := ansi.Strip(m.viewCredentials())
		// Join the rows from the Secret label down, without the borders.
		var joined string
		started := false
		for _, line := range strings.Split(view, "\n") {
			cell := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│"))
			if strings.HasPrefix(cell, "Secret") {
				started = true
				cell = strings.TrimSpace(strings.TrimPrefix(cell, "Secret"))
			}
			if !started {
				continue
			}
			if cell == "" {
				break
			}
			joined += cell
		}
		if joined != secret || strings.Contains(view, "…") {
			t.Fatalf("secret not whole at %d columns: %q\n%s", width, joined, view)
		}
	}
}

// A wrapped warning keeps its style on every line: the text is wrapped
// first, then each line is styled. Review: #102 comment 4785344752
// (follow-up).
func TestCredentialsWarningKeepsItsStyleWhenWrapped(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	m := newUsersModel(nil)
	m.width, m.height = 50, 30
	m.mode = usersShowCreds
	m.creds = credentialsModel{username: "alice", accessKeyID: "EXAMPLEKEYID0001", secretKey: "example-secret"}
	inner := popupInner(popupMedium, m.width)
	want := wrap("Save this secret now. It cannot be retrieved later.", inner)
	if len(want) < 2 {
		t.Fatalf("fixture must wrap the warning at %d columns", inner)
	}
	view := m.viewCredentials()
	for _, line := range want {
		if !strings.Contains(view, warningStyle.Render(line)) {
			t.Fatalf("warning line %q lost its style:\n%q", line, view)
		}
	}
}

// The refresh result names the users it skipped for customised policies,
// cleaned and at most five. Review: 4785343277.
func TestRefreshNamesUsersWithCustomisedPolicies(t *testing.T) {
	two := refreshNotes(awsClient.RefreshResult{Customised: []string{"alice", "demo-uploader"}})
	if want := ` Skipped 2 users with customised policies ("alice", "demo-uploader"); edit in IAM.`; two != want {
		t.Fatalf("notes = %q, want %q", two, want)
	}
	if odd := refreshNotes(awsClient.RefreshResult{Customised: []string{"demo-\x1b[2Juploader"}}); strings.ContainsRune(odd, 0x1b) {
		t.Fatalf("notes carry a raw escape: %q", odd)
	}
	many := refreshNotes(awsClient.RefreshResult{Customised: []string{"u1", "u2", "u3", "u4", "u5", "u6", "u7"}})
	if !strings.Contains(many, `"u5" and 2 more); edit in IAM.`) {
		t.Fatalf("notes = %q", many)
	}
}
