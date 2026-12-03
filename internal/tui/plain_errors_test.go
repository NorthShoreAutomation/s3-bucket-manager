package tui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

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

// Every screen and dialog, with every error slot holding a denial carrying
// IDs and ARNs, shows only plain error lines.
func TestNoScreenShowsRawErrorIdentifiers(t *testing.T) {
	denied := func(op, action string) error { return awstest.Denied("S3", op, action) }
	iamDenied := awstest.Denied("IAM", "DeleteUserPolicy", "iam:DeleteUserPolicy")
	withErrors := func(a App) App {
		for _, kind := range []errKind{errBuckets, errDeleteBucket, errCreate, errBrowse, errFolder, errFolderCount, errDelete, errTransfer, errPrefixes, errUsers, errPicker, errAccess, errOpen, errOther} {
			a.buckets.errs.set(kind, denied("ListObjectsV2", "s3:ListBucket"))
		}
		a.buckets.errs.set(errCreate, &awsClient.PartialBucketCreationError{Bucket: "example-bucket", Err: denied("PutPublicAccessBlock", "s3:PutBucketPublicAccessBlock")})
		a.buckets.errs.set(errDelete, &annotatedError{prefix: "Deleting folder... 10 objects removed; ", err: denied("DeleteObjects", "s3:DeleteObject")})
		a.users.setMessageError("", &awsClient.PartialUserDeletionError{Username: "sample-user", Step: "removing policy \"s3m-bucket-access\"", Err: iamDenied})
		a.users.setDetailError(iamDenied)
		a.users.errs.set(errUserPicker, denied("ListBuckets", "s3:ListAllMyBuckets"))
		a.users.creds.saveErr = iamDenied
		// The access record holds denials whose raw errors carry IDs and ARNs.
		for _, err := range []error{
			denied("DeleteObject", "s3:DeleteObject"), denied("PutObject", "s3:PutObject"),
			denied("GetBucketPolicy", "s3:GetBucketPolicy"), denied("ListBuckets", "s3:ListAllMyBuckets"), iamDenied,
		} {
			a.access.observeError("example-bucket", a.buckets.files.prefix, err)
		}
		a.access.recordPolicy([]model.BucketAccess{{Bucket: "example-bucket", Permission: model.PermReadWrite}})
		return a
	}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 15}} {
		for _, mode := range allBucketModes() {
			for tab := range 3 {
				t.Run(fmt.Sprintf("%dx%d/bucket-mode-%d/tab-%d", size[0], size[1], mode, tab), func(t *testing.T) {
					a := withErrors(screenFixture(size[0], size[1]))
					a.buckets.mode = mode
					goToTab(&a.buckets, tab)
					view := a.View()
					assertFixtureBounds(t, view, size[0], size[1])
					assertNoRawIdentifiers(t, view)
				})
			}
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
			openListed(&a.buckets)
			goToTab(&a.buckets, 2)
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
				openListed(&a.buckets)
				goToTab(&a.buckets, tab)
				a.buckets.errs.clear(bucketErrorKinds...)
				step(&a, key("?"))
				if commandsOf(a) == nil {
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
			signIn := awstest.Denied("STS", "GetCallerIdentity", "sts:GetCallerIdentity")
			dialog := func() *profileDialog {
				return &profileDialog{names: []string{"default", "broken", "other"}, current: "default", cursor: 1,
					ident: map[string]profileOutcome{"broken": {err: signIn}, "other": {err: errors.New("operation error STS: GetCallerIdentity, RequestID: abc, arn:aws:iam::123456789012:user/x")}},
					err:   signIn, loadErr: errors.New("open /home/x/.aws/config: arn:aws:iam::123456789012:root")}
			}
			for _, details := range []bool{false, true} {
				a := a
				openProfileDialog(&a, dialog())
				if details {
					showErrorDetails(&a, signIn)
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
			setBuckets(&a.buckets)
			assertNoRawIdentifiers(t, a.View())
			setBuckets(&a.buckets, []bucketItem{{name: "example-bucket"}}...)
			openListed(&a.buckets)
			setBrowse(&a.buckets)
			assertNoRawIdentifiers(t, a.View())
		})
		for _, mode := range allUsersModes() {
			t.Run(fmt.Sprintf("%dx%d/user-mode-%d", size[0], size[1], mode), func(t *testing.T) {
				a := withErrors(screenFixture(size[0], size[1]))
				setFixtureUsersMode(&a, mode)
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				assertNoRawIdentifiers(t, view)
			})
		}
		t.Run(fmt.Sprintf("%dx%d/dialogs", size[0], size[1]), func(t *testing.T) {
			a := withErrors(screenFixture(size[0], size[1]))
			openListed(&a.buckets)
			review := &transferReview{upload: true, source: "/tmp/example.txt", key: "example.txt", err: denied("PutObject", "s3:PutObject")}
			a.buckets.popup = review
			assertNoRawIdentifiers(t, a.View())
			a.buckets.popup = nil

			share := newShare(nil, "example-bucket", "example.txt", "us-west-2")
			share.stage = shareReview
			share, _ = share.Update(sharePreparedMsg{request: share.request.id, err: denied("GetObject", "s3:GetObject")})
			share.stage = shareReview
			a.buckets.popup = &share
			assertNoRawIdentifiers(t, a.View())
			a.buckets.popup = nil

			upload := newURLUpload(nil, "example-bucket", "us-west-2", "")
			upload.width = size[0]
			upload, _ = upload.Update(urlUploadResolveFailedMsg{ID: upload.id, err: denied("HeadObject", "s3:GetObject")})
			a.buckets.popup = &upload
			assertNoRawIdentifiers(t, a.View())
		})
	}
}

// browseDeniedS3 denies listing and bucket listing.
type browseDeniedS3 struct{ awsClient.S3API }

func (browseDeniedS3) ListObjectsV2(context.Context, *s3.ListObjectsV2Input, ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	return nil, awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket")
}

func (browseDeniedS3) ListBuckets(context.Context, *s3.ListBucketsInput, ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	return nil, awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
}

func deniedApp(t *testing.T) *App {
	t.Helper()
	app := NewApp(&awsClient.Client{S3: browseDeniedS3{}, IAM: selfReadIAM{}})
	step(&app, tea.WindowSizeMsg{Width: 100, Height: 30})
	setBuckets(&app.buckets, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
	openListed(&app.buckets)
	app.buckets.loading = false
	app.buckets.open.usersLoading = false
	return &app
}

func TestDeniedBrowseShowsErrorNotEmptyFolder(t *testing.T) {
	app := deniedApp(t)
	app.buckets.loading = true
	step(app, app.buckets.loadBrowse()())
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
	app := deniedApp(t)
	app.buckets.mode = bucketsList
	setBuckets(&app.buckets)
	msg := runUntil(t, app.buckets.init(), func(m tea.Msg) bool { _, ok := m.(bucketErrorMsg); return ok })
	if msg == nil {
		t.Fatal("bucket load did not fail")
	}
	step(app, msg)
	plain := ansi.Strip(app.View())
	for _, want := range []string{"Not permitted", "List buckets not permitted", "lack s3:ListAllMyBuckets", "Press  o  to open a bucket by name", "o open by name"} {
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

// The details for a denied listing name the call; closing them restores
// the plain error line. TestBangOpensDetailsOnEveryScreen covers the keys.
func TestErrorDetailsShowTheCallAndCloseToThePlainLine(t *testing.T) {
	app := deniedApp(t)
	step(app, app.buckets.loadBrowse()())
	step(app, key("!"))
	plain := strings.Join(strings.Fields(ansi.Strip(app.View())), " ")
	for _, want := range []string{"Error details", "WHAT HAPPENED", "Service S3", "Operation ListObjectsV2", "Action s3:ListBucket", "Code AccessDenied (HTTP 403)", "Request ID " + awstest.RequestID} {
		if !strings.Contains(plain, want) {
			t.Fatalf("details missing %q:\n%s", want, plain)
		}
	}
	step(app, key("esc"))
	if app.buckets.errView != nil || app.buckets.mode != bucketDetail {
		t.Fatal("Esc did not close the details")
	}
	if plain := ansi.Strip(app.View()); strings.Contains(plain, "RequestID") || !strings.Contains(plain, "List files not permitted") {
		t.Fatalf("after closing details:\n%s", plain)
	}
}

func TestAccessErrorStaysOnAccessTabAndClearsOnLoad(t *testing.T) {
	app := deniedApp(t)
	request := app.buckets.open.prefixLoad.next()
	step(app, bucketErrorMsg{err: awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"), kind: errPrefixes, bucket: "bucket-a", request: request})
	if plain := ansi.Strip(app.View()); strings.Contains(plain[strings.Index(plain, "\n"):], "not permitted") {
		t.Fatalf("Access error shown on Files:\n%s", plain)
	}
	step(app, key("tab"))
	if plain := ansi.Strip(app.View()); !strings.Contains(plain, "List files not permitted") {
		t.Fatalf("Access error missing on Access:\n%s", plain)
	}
	step(app, prefixesLoadedMsg{bucket: "bucket-a", request: request, known: true})
	if plain := ansi.Strip(app.View()); strings.Contains(plain, "not permitted") {
		t.Fatalf("Access error stayed after a successful load:\n%s", plain)
	}
}

func TestAddUserPickerShowsItsDenial(t *testing.T) {
	app := deniedApp(t)
	goToTab(&app.buckets, 1)
	cmd := step(app, key("a"))
	if app.buckets.mode != bucketDetailPickUser || cmd == nil {
		t.Fatalf("picker did not open: mode=%v", app.buckets.mode)
	}
	step(app, cmd())
	plain := ansi.Strip(app.View())
	if !strings.Contains(plain, "IAM access denied") || !strings.Contains(plain, "could not be loaded") {
		t.Fatalf("picker hides its load error:\n%s", plain)
	}
	if strings.Contains(plain, "No matching users") {
		t.Fatalf("failed picker shown as empty:\n%s", plain)
	}
}

func TestUsersBucketPickerShowsDeniedListBuckets(t *testing.T) {
	app := deniedApp(t)
	app.screen = screenUsers
	setUsersMode(&app.users, usersCreate)
	editUsersDraft(&app.users, func(d *usersDraft) { d.name = "new-user" })
	cmd := step(app, key("enter"))
	if usersModeOf(app.users) != usersCreateBuckets || cmd == nil {
		t.Fatalf("bucket picker did not open: mode=%v", usersModeOf(app.users))
	}
	step(app, cmd())
	plain := ansi.Strip(app.View())
	for _, want := range []string{"List buckets not permitted", "These credentials can't list buckets.", "! details"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	assertNoRawIdentifiers(t, plain)
	step(app, key("!"))
	if !strings.Contains(usersDetails(app.users), "ListBuckets") {
		t.Fatal("! did not open picker error details")
	}
}

func TestPartialUserDeletionShowsStepAndCompletedParts(t *testing.T) {
	err := &awsClient.PartialUserDeletionError{
		Username:  "sample-user",
		Step:      "deleting access key \"AKIAEXAMPLE\"",
		Completed: []string{"removed policy \"s3m-bucket-access\""},
		Err:       awstest.Denied("IAM", "DeleteAccessKey", "iam:DeleteAccessKey"),
	}
	app := deniedApp(t)
	app.screen = screenUsers
	setUsersMode(&app.users, usersConfirmDelete)
	app.users.list.loading = false
	editUsersDraft(&app.users, func(d *usersDraft) { d.deleteUser = "sample-user" })
	app.users.mutation.id = 7
	step(app, usersResultMsg{id: 7, kind: "delete", username: "sample-user", err: err})
	// A partial deletion opens the partial-failure popup.
	if failureOf(*app) == nil {
		t.Fatalf("no popup:\n%s", ansi.Strip(app.View()))
	}
	plain := strings.Join(failureOf(*app).lines, " ")
	for _, want := range []string{"sample-user", "stopped at deleting access key", "Delete access key not permitted", "Done: removed policy", "still exists"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	view := ansi.Strip(app.View())
	if !strings.Contains(view, "Enter ok ─ ! details") || strings.Contains(view, "Error:") {
		t.Fatalf("popup hints or a repeated error line:\n%s", view)
	}
	assertNoRawIdentifiers(t, view)
	step(app, key("!"))
	if !strings.Contains(ansi.Strip(app.View()), awstest.RequestID) {
		t.Fatal("! did not open user deletion details")
	}
	step(app, key("esc"))
	step(app, key("enter"))
	if failureOf(*app) != nil || usersModeOf(app.users) != usersConfirmDelete {
		t.Fatal("Esc then Enter did not close details and the popup")
	}
}

func TestErrorLineKeepsS3mContext(t *testing.T) {
	denied := awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject")
	cases := []struct {
		err  error
		want []string
	}{
		{&annotatedError{prefix: "Deleting folder... 1,200 objects removed; ", err: denied}, []string{"1,200 objects removed", "Delete not permitted"}},
		{&awsClient.PartialUserCreationError{Username: "u", Step: "creating access key", Err: denied}, []string{"\"u\" was created", "creating access key failed", "Delete not permitted"}},
		{&awsClient.PartialBucketCreationError{Bucket: "b", Err: denied}, []string{"\"b\" was created", "Delete not permitted"}},
		{fmt.Errorf("could not read bucket policy: %w: %w", awsClient.ErrPolicyUnreadable, awstest.Denied("S3", "GetBucketPolicy", "s3:GetBucketPolicy")), []string{"Bucket policy not readable", "s3:GetBucketPolicy"}},
		{fmt.Errorf("cannot check destination: %w: %w", awsClient.ErrDestinationUnverifiable, awstest.Denied("S3", "HeadObject", "s3:GetObject")), []string{"Can't check the destination", "s3:GetObject"}},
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

// usersDetails is the text of the users screens' open error details.
func usersDetails(m usersModel) string {
	if m.errView == nil {
		return ""
	}
	return errorDetails(m.errView.err)
}

// An invalid bucket name is a validation message with nothing behind it,
// so neither Open by name nor Create bucket offers its details.
func TestBucketNameValidationOffersNoDetails(t *testing.T) {
	for _, c := range []struct {
		name string
		open string
		kind errKind
	}{{"open by name", "o", errOpen}, {"create", "c", errCreate}} {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			a.screen = screenBuckets
			a.buckets.mode = bucketsList
			a.buckets.errs.clear(bucketErrorKinds...)
			step(&a, key(c.open))
			typeText(&a, "Bad_Name")
			step(&a, key("enter"))
			err := a.buckets.errs.get(c.kind)
			if err == nil {
				t.Fatal("the invalid name was not refused")
			}
			if hasDetails(err) {
				t.Errorf("validation error offers details: %T", err)
			}
			if view := ansi.Strip(a.View()); strings.Contains(view, "ctrl+o details") || strings.Contains(view, "! details") {
				t.Errorf("view offers details for a validation error:\n%s", view)
			}
		})
	}
}
