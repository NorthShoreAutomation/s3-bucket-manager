package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// deniedWithIDs is a denial shaped like a real SDK error: its text carries a
// request ID, a host ID, ARNs and an account number.
func deniedWithIDs(service, op, action string) error {
	message := fmt.Sprintf("User: arn:aws:iam::123456789012:user/restricted is not authorized to perform: %s on resource: \"arn:aws:s3:::example-bucket\" because no identity-based policy allows the %s action (HostID: Zm9vYmFyHostIDvalue=)", action, action)
	return &smithy.OperationError{ServiceID: service, OperationName: op, Err: &awshttp.ResponseError{
		RequestID: "REQ1234567890ABCD",
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}}},
			Err:      &smithy.GenericAPIError{Code: "AccessDenied", Message: message},
		},
	}}
}

var accountNumber = regexp.MustCompile(`\b\d{12}\b`)

func assertNoRawIdentifiers(t *testing.T, view string) {
	t.Helper()
	plain := ansi.Strip(view)
	for _, banned := range []string{"RequestID", "HostID", "arn:aws"} {
		if strings.Contains(plain, banned) {
			t.Fatalf("view shows %q:\n%s", banned, plain)
		}
	}
	if accountNumber.MatchString(plain) {
		t.Fatalf("view shows an account number:\n%s", plain)
	}
}

func TestRawErrorFixtureIsRealistic(t *testing.T) {
	raw := deniedWithIDs("S3", "ListObjectsV2", "s3:ListBucket").Error()
	for _, want := range []string{"RequestID", "HostID", "arn:aws", "123456789012"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("fixture error lacks %q: %s", want, raw)
		}
	}
}

// Every screen and dialog, with every error slot holding a denial carrying
// IDs and ARNs, shows only plain error lines.
func TestNoScreenShowsRawErrorIdentifiers(t *testing.T) {
	denied := func(op, action string) error { return deniedWithIDs("S3", op, action) }
	iamDenied := deniedWithIDs("IAM", "DeleteUserPolicy", "iam:DeleteUserPolicy")
	withErrors := func(a App) App {
		for _, kind := range []string{"buckets", "delete-bucket", "create", "browse", "folder", "folder-count", "delete", "transfer", "prefix", "prefixes", "users", "picker", "access", "metadata", "open", "other"} {
			a.buckets.setError(kind, denied("ListObjectsV2", "s3:ListBucket"))
		}
		a.buckets.setError("create", &awsClient.PartialBucketCreationError{Bucket: "example-bucket", Err: denied("PutPublicAccessBlock", "s3:PutBucketPublicAccessBlock")})
		a.buckets.setError("delete", &annotatedError{prefix: "Deleting folder... 10 objects removed; ", err: denied("DeleteObjects", "s3:DeleteObject")})
		a.users.setMessageError("", &awsClient.PartialUserDeletionError{Username: "sample-user", Step: "removing policy \"s3m-bucket-access\"", Err: iamDenied})
		a.users.setDetailError(iamDenied)
		a.users.pickerErr = denied("ListBuckets", "s3:ListAllMyBuckets")
		a.users.creds.saveError = errorLine(iamDenied)
		a.users.creds.saveErr = iamDenied
		// The access record holds denials whose raw errors carry IDs and ARNs.
		for _, err := range []error{
			denied("DeleteObject", "s3:DeleteObject"), denied("PutObject", "s3:PutObject"),
			denied("GetBucketPolicy", "s3:GetBucketPolicy"), denied("ListBuckets", "s3:ListAllMyBuckets"), iamDenied,
		} {
			a.access.ObserveError("example-bucket", a.buckets.browsePrefix, err)
		}
		a.access.RecordPolicy([]model.BucketAccess{{Bucket: "example-bucket", Permission: model.PermReadWrite}})
		return a
	}
	bucketCases := []struct {
		mode bucketsMode
		tab  int
	}{
		{bucketsList, 0}, {bucketsCreate, 0}, {bucketsConfirmDeleteNonEmpty, 0},
		{bucketDetail, 0}, {bucketDetail, 1}, {bucketDetail, 2},
		{bucketDetailAddPrefix, 0}, {bucketDetailAddFolder, 0}, {bucketDetailConfirm, 0}, {bucketDetailConfirm, 1},
		{bucketDetailDeleteFolder, 0}, {bucketDetailDeleteSelection, 0}, {bucketDetailPickUser, 1},
		{bucketDetailPickPerm, 1}, {bucketDetailConfirmRemoveUser, 1}, {bucketsOpenByName, 0},
	}
	userModes := []usersMode{usersList, usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview, usersConfirmDelete,
		usersShowCreds, usersDetail, usersDetailPickBucket, usersDetailPickPerm, usersDetailConfirmRemove, usersDetailReview,
		usersKeys, usersKeyReview, usersKeyDelete, usersRefreshPolicies}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, c := range bucketCases {
			t.Run(fmt.Sprintf("%dx%d/bucket-mode-%d/tab-%d", size[0], size[1], c.mode, c.tab), func(t *testing.T) {
				a := withErrors(screenFixture(size[0], size[1]))
				a.buckets.mode = c.mode
				a.buckets.detailTab = c.tab
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				assertNoRawIdentifiers(t, view)
			})
		}
		t.Run(fmt.Sprintf("%dx%d/bucket-list-without-listing", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			a.buckets.listDenied = true
			a.buckets.ownBuckets = []model.BucketAccess{{Bucket: "example-bucket", Permission: model.PermReadWrite}}
			a.buckets.recent = []recentBucket{{Name: "recent-bucket", Region: "eu-west-1"}}
			a.buckets.refreshFallbackList()
			view := a.View()
			assertFixtureBounds(t, view, size[0], size[1])
			assertNoRawIdentifiers(t, view)
			a.buckets.ownBuckets, a.buckets.recent = nil, nil
			a.buckets.refreshFallbackList()
			view = a.View()
			assertFixtureBounds(t, view, size[0], size[1])
			assertNoRawIdentifiers(t, view)
		})
		t.Run(fmt.Sprintf("%dx%d/details-your-access", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			a.buckets.mode = bucketDetail
			a.buckets.detailTab = 2
			for offset := 0; offset < 30; offset += 3 {
				a.buckets.dialogOffset = offset
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				assertNoRawIdentifiers(t, view)
			}
		})
		t.Run(fmt.Sprintf("%dx%d/commands-with-denied-rows", size[0], size[1]), func(t *testing.T) {
			for _, tab := range []int{0, 1, 2} {
				a := withErrors(screenFixture(size[0], size[1]))
				a.buckets.mode = bucketDetail
				a.buckets.detailTab = tab
				a.buckets.clearError(bucketErrorKinds...)
				step(&a, key("?"))
				if a.commands == nil {
					t.Fatal("? did not open Commands")
				}
				view := a.View()
				if tab == 0 && size[1] >= 24 && !strings.Contains(ansi.Strip(view), "not permitted") {
					t.Fatalf("no denied row:\n%s", ansi.Strip(view))
				}
				assertFixtureBounds(t, view, size[0], size[1])
				assertNoRawIdentifiers(t, view)
			}
		})
		t.Run(fmt.Sprintf("%dx%d/profile-dialog", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			signIn := deniedWithIDs("STS", "GetCallerIdentity", "sts:GetCallerIdentity")
			a.profiles = &profileDialog{names: []string{"default", "broken", "other"}, current: "default", cursor: 1,
				ident: map[string]profileOutcome{"broken": {err: signIn}, "other": {err: errors.New("operation error STS: GetCallerIdentity, RequestID: abc, arn:aws:iam::123456789012:user/x")}},
				err:   signIn, loadErr: errors.New("open /home/x/.aws/config: arn:aws:iam::123456789012:root")}
			for _, details := range []bool{false, true} {
				a.profiles.details = nil
				if details {
					a.profiles.details = newErrorDetails(signIn)
				}
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				if !details {
					assertNoRawIdentifiers(t, view)
				}
			}
		})
		t.Run(fmt.Sprintf("%dx%d/empty-lists", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			a.buckets.items = nil
			assertNoRawIdentifiers(t, a.View())
			a.buckets.items = []bucketItem{{name: "example-bucket"}}
			a.buckets.mode = bucketDetail
			a.buckets.browseItems = nil
			assertNoRawIdentifiers(t, a.View())
		})
		for _, mode := range userModes {
			t.Run(fmt.Sprintf("%dx%d/user-mode-%d", size[0], size[1], mode), func(t *testing.T) {
				a := withErrors(screenFixture(size[0], size[1]))
				a.screen = screenUsers
				a.users.mode = mode
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				assertNoRawIdentifiers(t, view)
			})
		}
		t.Run(fmt.Sprintf("%dx%d/dialogs", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			a.buckets.mode = bucketDetail
			review := &transferReview{upload: true, source: "/tmp/example.txt", key: "example.txt", err: denied("PutObject", "s3:PutObject")}
			a.buckets.transferReview = review
			assertNoRawIdentifiers(t, a.View())
			a.buckets.transferReview = nil

			share := newShare(nil, "example-bucket", "example.txt", "us-west-2")
			share.stage = shareReview
			share, _ = share.Update(sharePreparedMsg{request: share.request, err: denied("GetObject", "s3:GetObject")})
			share.stage = shareReview
			a.buckets.share = &share
			assertNoRawIdentifiers(t, a.View())
			a.buckets.share = nil

			upload := newURLUpload(nil, "example-bucket", "us-west-2", "")
			upload.width = size[0]
			upload, _ = upload.Update(urlUploadResolveFailedMsg{ID: upload.id, err: denied("HeadObject", "s3:GetObject")})
			a.buckets.urlUpload = &upload
			assertNoRawIdentifiers(t, a.View())
		})
	}
}

// browseDeniedS3 denies listing and bucket listing.
type browseDeniedS3 struct{ awsClient.S3API }

func (browseDeniedS3) ListObjectsV2(context.Context, *s3.ListObjectsV2Input, ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	return nil, deniedWithIDs("S3", "ListObjectsV2", "s3:ListBucket")
}

func (browseDeniedS3) ListBuckets(context.Context, *s3.ListBucketsInput, ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	return nil, deniedWithIDs("S3", "ListBuckets", "s3:ListAllMyBuckets")
}

// usersDeniedIAM denies every user listing.
type usersDeniedIAM struct{ awsClient.IAMAPI }

func (usersDeniedIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	return nil, deniedWithIDs("IAM", "ListUsers", "iam:ListUsers")
}

func deniedApp(t *testing.T) (*App, func(tea.Msg) tea.Cmd) {
	t.Helper()
	app := NewApp(&awsClient.Client{S3: browseDeniedS3{}, IAM: usersDeniedIAM{}})
	next, _ := app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app = next.(App)
	app.buckets.items = []bucketItem{{name: "bucket-a", region: "us-west-2"}}
	app.buckets.fullBuckets = append([]bucketItem(nil), app.buckets.items...)
	app.buckets.mode = bucketDetail
	app.buckets.loading = false
	app.buckets.bucketUsersLoading = false
	step := func(msg tea.Msg) tea.Cmd {
		next, cmd := app.Update(msg)
		app = next.(App)
		return cmd
	}
	return &app, step
}

func TestDeniedBrowseShowsErrorNotEmptyFolder(t *testing.T) {
	app, step := deniedApp(t)
	app.buckets.loading = true
	step(app.buckets.loadBrowse()())
	plain := ansi.Strip(app.View())
	if strings.Contains(plain, "This folder is empty") {
		t.Fatalf("failed listing shown as empty:\n%s", plain)
	}
	for _, want := range []string{"List files not permitted", "s3:ListBucket", "Press r to retry", "╰─ ! details ─"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	assertNoRawIdentifiers(t, plain)
}

func TestDeniedListBucketsSuggestsOpeningABucket(t *testing.T) {
	app, step := deniedApp(t)
	app.buckets.mode = bucketsList
	app.buckets.items = nil
	msg := runUntil(t, app.buckets.init(), func(m tea.Msg) bool { _, ok := m.(bucketErrorMsg); return ok })
	if msg == nil {
		t.Fatal("bucket load did not fail")
	}
	step(msg)
	plain := ansi.Strip(app.View())
	for _, want := range []string{"Not permitted", "This key can't list buckets.", "Needs s3:ListAllMyBuckets", "Press  o  to open a bucket by name", "o open by name"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	// The empty state replaces the error line, the table and the actions
	// this key cannot take.
	for _, unwanted := range []string{"No buckets found", "Error:", "NAME", "0 entries", "c create", "x delete", "U users"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("denied list shows %q:\n%s", unwanted, plain)
		}
	}
	assertNoRawIdentifiers(t, plain)
}

func TestErrorDetailsOpenWithBangAndCloseWithEsc(t *testing.T) {
	app, step := deniedApp(t)
	step(app.buckets.loadBrowse()())
	step(key("e"))
	if app.buckets.inspectText != "" {
		t.Fatal("e opened details")
	}
	step(key("!"))
	plain := strings.Join(strings.Fields(ansi.Strip(app.View())), " ")
	for _, want := range []string{"Error details", "WHAT HAPPENED", "Service S3", "Operation ListObjectsV2", "Action s3:ListBucket", "Code AccessDenied (HTTP 403)", "Request ID REQ1234567890ABCD"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("details missing %q:\n%s", want, plain)
		}
	}
	step(tea.KeyMsg{Type: tea.KeyEsc})
	if app.buckets.inspectText != "" || app.buckets.mode != bucketDetail {
		t.Fatal("Esc did not close the details")
	}
	if plain := ansi.Strip(app.View()); strings.Contains(plain, "RequestID") || !strings.Contains(plain, "List files not permitted") {
		t.Fatalf("after closing details:\n%s", plain)
	}
}

func TestAccessTabUsesBangForDetails(t *testing.T) {
	app, step := deniedApp(t)
	app.buckets.detailTab = 1
	step(bucketErrorMsg{err: deniedWithIDs("S3", "ListObjectsV2", "s3:ListBucket"), kind: "prefixes", bucket: "bucket-a"})
	if plain := ansi.Strip(app.View()); !strings.Contains(plain, "─ ! details ─") || strings.Contains(plain, "Details\n") && strings.Contains(plain, "E: Details") {
		t.Fatalf("Access notice lacks ! details:\n%s", plain)
	}
	step(key("E"))
	if app.buckets.inspectText != "" {
		t.Fatal("E still opens details")
	}
	step(key("!"))
	if !strings.Contains(app.buckets.inspectText, "REQ1234567890ABCD") {
		t.Fatal("! did not open details on Access")
	}
}

func TestAccessErrorStaysOnAccessTabAndClearsOnLoad(t *testing.T) {
	app, step := deniedApp(t)
	request := nextRequest(app.buckets.prefixRequests)
	step(bucketErrorMsg{err: deniedWithIDs("S3", "ListObjectsV2", "s3:ListBucket"), kind: "prefixes", bucket: "bucket-a", request: request})
	if plain := ansi.Strip(app.View()); strings.Contains(plain[strings.Index(plain, "\n"):], "not permitted") {
		t.Fatalf("Access error shown on Files:\n%s", plain)
	}
	step(tea.KeyMsg{Type: tea.KeyTab})
	if plain := ansi.Strip(app.View()); !strings.Contains(plain, "List files not permitted") {
		t.Fatalf("Access error missing on Access:\n%s", plain)
	}
	step(prefixesLoadedMsg{bucket: "bucket-a", request: request, known: true})
	if plain := ansi.Strip(app.View()); strings.Contains(plain, "not permitted") {
		t.Fatalf("Access error stayed after a successful load:\n%s", plain)
	}
}

func TestAddUserPickerShowsItsDenial(t *testing.T) {
	app, step := deniedApp(t)
	app.buckets.detailTab = 1
	cmd := step(key("a"))
	if app.buckets.mode != bucketDetailPickUser || cmd == nil {
		t.Fatalf("picker did not open: mode=%v", app.buckets.mode)
	}
	step(cmd())
	plain := ansi.Strip(app.View())
	if !strings.Contains(plain, "IAM access denied") || !strings.Contains(plain, "could not be loaded") {
		t.Fatalf("picker hides its load error:\n%s", plain)
	}
	if strings.Contains(plain, "No matching users") {
		t.Fatalf("failed picker shown as empty:\n%s", plain)
	}
}

func TestUsersBucketPickerShowsDeniedListBuckets(t *testing.T) {
	app, step := deniedApp(t)
	app.screen = screenUsers
	app.users.mode = usersCreate
	app.users.nameInput.SetValue("new-user")
	cmd := step(tea.KeyMsg{Type: tea.KeyEnter})
	if app.users.mode != usersCreateBuckets || cmd == nil {
		t.Fatalf("bucket picker did not open: mode=%v", app.users.mode)
	}
	step(cmd())
	plain := ansi.Strip(app.View())
	for _, want := range []string{"List buckets not permitted", "These credentials can't list buckets.", "! details"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	assertNoRawIdentifiers(t, plain)
	step(key("!"))
	if !strings.Contains(app.users.inspectText, "ListBuckets") {
		t.Fatal("! did not open picker error details")
	}
}

func TestPartialUserDeletionShowsStepAndCompletedParts(t *testing.T) {
	err := &awsClient.PartialUserDeletionError{
		Username:  "sample-user",
		Step:      "deleting access key \"AKIAEXAMPLE\"",
		Completed: []string{"removed policy \"s3m-bucket-access\""},
		Err:       deniedWithIDs("IAM", "DeleteAccessKey", "iam:DeleteAccessKey"),
	}
	app, step := deniedApp(t)
	app.screen = screenUsers
	app.users.mode = usersConfirmDelete
	app.users.loading = false
	app.users.deleteUser = "sample-user"
	app.users.mutationRequest = 7
	step(usersResultMsg{id: 7, kind: "delete", username: "sample-user", err: err})
	// A partial deletion opens the partial-failure popup.
	if app.popup == nil {
		t.Fatalf("no popup:\n%s", ansi.Strip(app.View()))
	}
	plain := strings.Join(app.popup.lines, " ")
	for _, want := range []string{"sample-user", "stopped at deleting access key", "Delete access key not permitted", "Done: removed policy", "still exists"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	view := ansi.Strip(app.View())
	if !strings.Contains(view, "Enter ok · ! details") || strings.Contains(view, "Error:") {
		t.Fatalf("popup hints or a repeated error line:\n%s", view)
	}
	assertNoRawIdentifiers(t, view)
	step(key("!"))
	if !strings.Contains(ansi.Strip(app.View()), "REQ1234567890ABCD") {
		t.Fatal("! did not open user deletion details")
	}
	step(tea.KeyMsg{Type: tea.KeyEsc})
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if app.popup != nil || app.users.mode != usersConfirmDelete {
		t.Fatal("Esc then Enter did not close details and the popup")
	}
}

func TestUsersAccessListUsesBangForDetails(t *testing.T) {
	app, step := deniedApp(t)
	app.screen = screenUsers
	app.users.mode = usersDetail
	app.users.detailUser = "sample-user"
	app.users.detailRequest = 3
	step(usersResultMsg{id: 3, kind: "access", username: "sample-user", err: deniedWithIDs("IAM", "GetUserPolicy", "iam:GetUserPolicy")})
	if plain := ansi.Strip(app.View()); !strings.Contains(plain, "! details") || strings.Contains(plain, "Details") || !strings.Contains(plain, "Read user access not permitted") {
		t.Fatalf("user access error line:\n%s", plain)
	}
	step(key("E"))
	step(key("e")) // e edits; it never opens details
	if app.users.inspectText != "" {
		t.Fatal("E or e opened details")
	}
	if app.users.mode != usersDetail {
		step(tea.KeyMsg{Type: tea.KeyEsc})
	}
	step(key("!"))
	if !strings.Contains(app.users.inspectText, "GetUserPolicy") {
		t.Fatal("! did not open details")
	}
}

func TestErrorLineKeepsS3mContext(t *testing.T) {
	denied := deniedWithIDs("S3", "DeleteObjects", "s3:DeleteObject")
	cases := []struct {
		err  error
		want []string
	}{
		{&annotatedError{prefix: "Deleting folder... 1,200 objects removed; ", err: denied}, []string{"1,200 objects removed", "Delete not permitted"}},
		{&awsClient.PartialUserCreationError{Username: "u", Step: "creating access key", Err: denied}, []string{"\"u\" was created", "creating access key failed", "Delete not permitted"}},
		{&awsClient.PartialBucketCreationError{Bucket: "b", Err: denied}, []string{"\"b\" was created", "Delete not permitted"}},
		{fmt.Errorf("could not read bucket policy: %w: %w", awsClient.ErrPolicyUnreadable, deniedWithIDs("S3", "GetBucketPolicy", "s3:GetBucketPolicy")), []string{"Bucket policy not readable", "s3:GetBucketPolicy"}},
		{fmt.Errorf("cannot check destination: %w: %w", awsClient.ErrDestinationUnverifiable, deniedWithIDs("S3", "HeadObject", "s3:GetObject")), []string{"Can't check the destination", "s3:GetObject"}},
		{errors.Join(denied, errors.New("local cleanup failed")), []string{"Delete not permitted", "local cleanup failed"}},
		{errors.New("plain local\nfailure"), []string{"plain local failure"}},
	}
	for _, c := range cases {
		line := errorLine(c.err)
		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Errorf("errorLine(%v) = %q, missing %q", c.err, line, want)
			}
		}
		if strings.Contains(line, "\n") {
			t.Errorf("errorLine is not one line: %q", line)
		}
		assertNoRawIdentifiers(t, line)
	}
}
