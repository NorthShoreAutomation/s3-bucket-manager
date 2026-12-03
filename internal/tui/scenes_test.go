package tui

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/progress"
)

// The narrative scenes every layout, golden and flow test starts from:
// layoutApp is a restricted-key session in a sample bucket, and each scene
// in layoutScenes moves it to one screen or dialog.

// layoutApp is a restricted-key session in a sample bucket. It renders
// sample data only and never calls a live service.
func layoutApp(width, height int) App {
	client := &awsClient.Client{Profile: "dev-profile", Region: "us-east-1", Account: "000000000000", CallerARN: "arn:aws:iam::000000000000:user/demo-uploader"}
	a := NewApp(client)
	step(&a, tea.WindowSizeMsg{Width: width, Height: height})
	b := &a.buckets
	b.loading = false
	b.items = []bucketItem{{name: "demo-media-archive", region: "us-west-2", created: "2026-06-30", accessKnown: true, statsChecked: true,
		statsErr: awstest.Denied("CloudWatch", "GetMetricStatistics", "cloudwatch:GetMetricStatistics")}}
	b.fullBuckets = append([]bucketItem(nil), b.items...)
	b.mode = bucketDetail
	b.browsePrefix = "clients/acme/"
	modified := time.Date(2026, 11, 2, 13, 28, 0, 0, time.Local)
	b.browseItems = []awsClient.BrowseItem{
		{Name: "archive/", Key: "clients/acme/archive/", IsFolder: true},
		{Name: "2026-11-2_ACM_v1.zip", Key: "clients/acme/2026-11-2_ACM_v1.zip", Size: 56728371, LastModified: modified},
		{Name: "ACME quarterly reconciliation export with all regional subsidiaries FINAL (3).xlsx", Key: "clients/acme/ACME quarterly reconciliation export with all regional subsidiaries FINAL (3).xlsx", Size: 4812, LastModified: modified.Add(-48 * time.Hour)},
		{Name: "notes.txt", Key: "clients/acme/notes.txt", Size: 912, LastModified: modified.Add(-72 * time.Hour)},
	}
	b.fullBrowse = append([]awsClient.BrowseItem(nil), b.browseItems...)
	b.browseCursor = 1
	b.prefixes = []prefixItem{{prefix: "clients/"}, {prefix: "public/"}}
	b.policyNote = policyUnreadableNote(awstest.Denied("S3", "GetBucketPolicy", "s3:GetBucketPolicy"))
	b.bucketUsersLoading = false
	b.setError("users", awstest.Denied("IAM", "ListUsers", "iam:ListUsers"))
	a.screen = screenBucketDetail
	return a
}

type layoutScene struct {
	name  string
	setup func(a *App)
}

var layoutScenes = []layoutScene{
	{"files", func(a *App) {}},
	{"files-selected", func(a *App) {
		a.buckets.browseSelected = map[string]bool{"clients/acme/notes.txt": true, "clients/acme/2026-11-2_ACM_v1.zip": true}
	}},
	{"files-root-folders", func(a *App) {
		a.buckets.browsePrefix = ""
		a.buckets.browseItems = []awsClient.BrowseItem{{Name: "clients/", Key: "clients/", IsFolder: true}, {Name: "public/", Key: "public/", IsFolder: true}}
		a.buckets.browseCursor = 0
	}},
	{"empty-folder", func(a *App) { a.buckets.browseItems, a.buckets.fullBrowse = nil, nil; a.buckets.browseCursor = 0 }},
	{"files-list-denied", func(a *App) {
		a.buckets.browseItems = nil
		a.buckets.setError("browse", awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"))
	}},
	{"files-marked", func(a *App) {
		a.buckets.browseSelected = map[string]bool{"clients/acme/archive/": true, "clients/acme/2026-11-2_ACM_v1.zip": true, "clients/acme/notes.txt": true}
	}},
	{"files-deep-path", func(a *App) {
		a.buckets.browsePrefix = "clients/acme/projects/2026/quarterly-reconciliation-exports/final-deliverables/2026/"
	}},
	{"access-tab-location", func(a *App) { a.buckets.detailTab = 1 }},
	{"error-details-denied", func(a *App) {
		a.buckets.openErrorDetails(awstest.Denied("S3", "PutObject", "s3:PutObject"))
	}},
	{"error-details-throttled", func(a *App) {
		a.buckets.openErrorDetails(awstest.Err("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate.", awstest.WithRequestID(awstest.RequestID)))
	}},
	{"error-details-other", func(a *App) {
		a.buckets.openErrorDetails(errors.New("upload clients/acme/notes.txt: dial tcp: lookup s3.us-west-2.amazonaws.com: no such host"))
	}},
	{"notice-details-hint", func(a *App) {
		a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	}},
	{"checking-bucket-list", func(a *App) {
		setupBucketsList(a)
		for _, b := range a.buckets.items[1:] {
			a.access.setChecking(b.name, "", true, capListFiles)
		}
		a.access.Record("demo-media-archive", "", capListFiles, stateAllowed, sourceProbe, "")
	}},
	{"checking-folder", func(a *App) {
		a.buckets.browseCursor = 0
		a.access.setChecking("demo-media-archive", "clients/acme/archive/", true, folderProbeCapabilities...)
	}},
	{"confirm-name-folder", func(a *App) {
		a.buckets.mode = bucketDetailDeleteFolder
		a.buckets.folderDeleteKey, a.buckets.folderDeleteCnt, a.buckets.folderDeleteKnown = "clients/acme/archive/", 1200, true
		a.buckets.confirmField.start()
		a.buckets.confirmField.input.SetValue("archiv")
	}},
	{"confirm-name-selection", func(a *App) {
		a.buckets.browseSelected = map[string]bool{"clients/acme/notes.txt": true, "clients/acme/archive/": true}
		step(a, key("x"))
	}},
	{"confirm-yes-public", func(a *App) {
		a.buckets.items[0].policyKnown = true
		a.buckets.clearError("users")
		step(a, key("tab"))
		step(a, key("enter"))
	}},
	{"confirm-yes-mismatch", func(a *App) {
		a.buckets.items[0].policyKnown = true
		a.buckets.clearError("users")
		step(a, key("tab"))
		step(a, key("enter"))
		step(a, key("y"))
		step(a, key("enter"))
	}},
	{"confirm-review-grant", func(a *App) {
		a.screen = screenUsers
		a.users.mode = usersDetailReview
		a.users.detailUser, a.users.pendingAction, a.users.pendingBucket, a.users.pendingPermission = "reviewer", "add", "app-logs", model.PermRead
		a.users.confirmField.start()
	}},
	{"confirm-name-key", func(a *App) {
		setupUserKeys(a)
		a.users.keyCursor = 1
		step(a, key("x"))
	}},
	{"confirm-name-bucket", func(a *App) { setupBucketsList(a); step(a, key("x")) }},
	{"confirm-yes-remove-bucket-user", func(a *App) {
		accessReadableScene(a)
		for range 3 { // past the bucket and both folders to the first user
			step(a, key("j"))
		}
		step(a, key("x"))
	}},
	{"confirm-name-user", func(a *App) { usersListScene(a); step(a, key("x")) }},
	{"confirm-name-refresh", func(a *App) { usersListScene(a); step(a, key("R")) }},
	{"confirm-yes-remove-user-access", func(a *App) { userAccessScene(a); step(a, key("x")) }},
	{"confirm-yes-change-user-access", func(a *App) {
		userAccessScene(a)
		a.users.mode = usersDetailReview
		a.users.pendingAction, a.users.pendingBucket = "edit", "app-logs"
		a.users.pendingOld, a.users.pendingPermission = model.PermRead, model.PermReadWrite
		a.users.confirmField.start()
	}},
	{"confirm-review-create-key", func(a *App) {
		setupUserKeys(a)
		a.users.keys = a.users.keys[:1]
		step(a, key("c"))
	}},
	{"confirm-review-activate-key", func(a *App) { setupUserKeys(a); a.users.keyCursor = 1; step(a, key("t")) }},
	{"confirm-yes-deactivate-key", func(a *App) { setupUserKeys(a); step(a, key("t")) }},
	{"file-panel", func(a *App) { step(a, key("enter")) }},
	{"upload-chooser", func(a *App) { step(a, key("u")) }},
	{"commands-files", func(a *App) { step(a, key("?")) }},
	{"access-unreadable-iam-denied", func(a *App) { step(a, key("tab")) }},
	{"access-readable-users", accessReadableScene},
	{"commands-access", func(a *App) { step(a, key("tab")); step(a, key("?")) }},
	{"details-stats-denied", func(a *App) { a.buckets.detailTab = 2 }},
	{"details-stats-known", func(a *App) {
		b := &a.buckets.items[0]
		b.statsKnown, b.statsErr, b.objects, b.sizeBytes = true, nil, 63, 453400000
		b.statsUpdated = time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
		a.buckets.detailTab = 2
	}},
	{"confirm-delete-file", func(a *App) { step(a, key("x")) }},
	{"buckets-list", setupBucketsList},
	{"buckets-denied", func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.items, a.buckets.fullBuckets = nil, nil
		a.buckets.clearError(bucketErrorKinds...)
		a.buckets.listDenied = true
		a.buckets.listDeniedErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
		a.buckets.refreshFallbackList()
	}},
	{"buckets-denied-fallback-empty", func(a *App) {
		// Denied, the s3m policy names no bucket, nothing opened before.
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.items, a.buckets.fullBuckets = nil, nil
		a.buckets.clearError(bucketErrorKinds...)
		a.buckets.listDenied = true
		a.buckets.ownBuckets, a.buckets.recent = nil, nil
		a.buckets.listDeniedErr = awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")
		a.buckets.refreshFallbackList()
	}},
	{"buckets-from-policy", func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.clearError(bucketErrorKinds...)
		a.buckets.listDenied = true
		a.buckets.ownBuckets = []model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermReadWrite}, {Bucket: "app-review-drop", Permission: model.PermRead}}
		a.buckets.recent = []recentBucket{{Name: "app-logs", Region: "us-west-2"}}
		a.buckets.refreshFallbackList()
	}},
	{"open-by-name", func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.items, a.buckets.fullBuckets = nil, nil
		a.buckets.clearError(bucketErrorKinds...)
		a.buckets.listDenied = true
		a.buckets.refreshFallbackList()
		step(a, key("o"))
		for _, r := range "demo-media-archive" {
			step(a, key(string(r)))
		}
	}},
	{"open-by-name-invalid", func(a *App) {
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		a.buckets.clearError(bucketErrorKinds...)
		step(a, key("o"))
		a.buckets.openInput.SetValue("My_Bucket")
		step(a, key("enter"))
	}},
	{"access-unreadable", func(a *App) {
		a.buckets.clearError("users")
		a.buckets.bucketUsers = []bucketUserItem{{"demo-uploader", model.PermReadWrite}}
		step(a, key("tab"))
	}},
	{"files-record", func(a *App) { populateRecord(a) }},
	{"commands-denied", func(a *App) { populateRecord(a); step(a, key("?")) }},
	{"profile-dialog", func(a *App) {
		a.profiles = &profileDialog{names: []string{"default", "dev-profile", "review-ro", "expired", "sso-dev", "vault"}, current: "dev-profile", cursor: 2,
			ident: map[string]profileOutcome{
				"default":     {resolving: true},
				"dev-profile": {identity: "demo-uploader", info: awsClient.ProfileInfo{Kind: awsClient.ProfileIAMUser, Region: "us-east-1"}, lists: -1},
				"review-ro":   {identity: "reviewer", info: awsClient.ProfileInfo{Kind: awsClient.ProfileIAMUser, Region: "us-west-2"}, lists: 1},
				"expired":     {err: awstest.Denied("STS", "GetCallerIdentity", "sts:GetCallerIdentity"), info: awsClient.ProfileInfo{Kind: awsClient.ProfileIAMUser, Region: "us-west-2"}},
				"sso-dev":     {err: &annotatedError{prefix: "", err: errors.New("the SSO session has expired or is invalid")}, info: awsClient.ProfileInfo{Kind: awsClient.ProfileSSO, Region: "us-west-2"}},
				"vault":       {deferred: true, info: awsClient.ProfileInfo{Kind: awsClient.ProfileProcess, Region: "us-east-1", CredentialProcess: true}},
			}}
	}},
	{"popup-partial-delete", func(a *App) {
		a.buckets.bulkDeleting = true
		step(a, folderDeleteProgressMsg{deleted: 1200})
		step(a, bucketErrorMsg{err: awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject"), bucket: "demo-media-archive"})
	}},
	{"popup-credentials-expired", func(a *App) {
		a.started = true
		a.buckets.loading = true
		step(a, bucketErrorMsg{kind: "browse", bucket: "demo-media-archive", prefix: a.buckets.browsePrefix, request: a.buckets.browseRequests.Load(), err: awstest.APIErr("S3", "ListObjectsV2", "ExpiredToken", "The provided token has expired.")})
	}},
	{"users-list", usersListScene},
	{"user-access", userAccessScene},
	{"user-keys", setupUserKeys},
	{"popup-share", func(a *App) { step(a, key("s")) }},
	{"popup-path", func(a *App) { step(a, key("i")) }},
	{"popup-transfer-review", func(a *App) { transferScene(a, true) }},
	{"popup-transfer-progress", func(a *App) { progressScene(a, 34*1024*1024) }},
	{"popup-url-upload", func(a *App) { urlScene(a, "https://media.example.com/exports/2026-11-2_ACM_v1.zip") }},
	{"popup-url-upload-review", urlReviewScene},
	{"popup-file-picker", pickerScene},
	{"popup-assign-user", assignScene},
	{"popup-assign-user-2", func(a *App) { assignScene(a); step(a, key("j")); step(a, key("enter")) }},
	{"popup-add-access", addAccessScene},
	{"popup-add-access-2", func(a *App) { addAccessScene(a); step(a, key("enter")) }},
	{"popup-new-user-1", func(a *App) { newUserScene(a, 1) }},
	{"popup-new-user-2", func(a *App) { newUserScene(a, 2) }},
	{"popup-new-user-3", func(a *App) { newUserScene(a, 3) }},
	{"popup-new-user-4", func(a *App) { newUserScene(a, 4) }},
	{"popup-credentials", credentialsScene},
	{"popup-credentials-esc", func(a *App) { credentialsScene(a); step(a, key("esc")) }},
}

func setupBucketsList(a *App) {
	a.screen = screenBuckets
	a.buckets.mode = bucketsList
	a.buckets.items = append(a.buckets.items, bucketItem{name: "app-render-farm-scratch", region: "us-east-1", created: "2025-02-11"}, bucketItem{name: "app-logs", region: "us-west-2"})
	a.buckets.fullBuckets = append([]bucketItem(nil), a.buckets.items...)
	a.buckets.clearError(bucketErrorKinds...)
}

// accessReadableScene is the Access tab of a bucket whose policy and users
// were read: one public prefix and two users.
func accessReadableScene(a *App) {
	a.buckets.items[0].policyKnown = true
	a.buckets.prefixes[1].isPublic = true
	a.buckets.clearError("users")
	a.buckets.bucketUsers = []bucketUserItem{{"demo-uploader", model.PermReadWrite}, {"reviewer", model.PermRead}}
	step(a, key("tab"))
}

// userAccessScene is a user's bucket access list.
func userAccessScene(a *App) {
	a.screen = screenUsers
	a.users.mode = usersDetail
	a.users.detailUser = "demo-uploader"
	a.users.detailKnown = true
	a.users.detailAccess = []model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermReadWrite}, {Bucket: "app-logs", Permission: model.PermRead}}
}

func setupUserKeys(a *App) {
	a.screen = screenUsers
	a.users.mode = usersKeys
	a.users.detailUser = "demo-uploader"
	a.users.keyListKnown = true
	a.users.keys = []model.AccessKey{{AccessKeyID: "EXAMPLEKEYID0001", Status: "Active", CreateDate: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)}, {AccessKeyID: "EXAMPLEKEYID0002", Status: "Inactive", CreateDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}}
}

// populateRecord fills the access record for the open folder: listing and
// download allowed, upload and delete denied, the rest unknown.
func populateRecord(a *App) {
	bucket, prefix := a.buckets.currentBucketName(), a.buckets.browsePrefix
	a.access.ObserveSuccess(bucket, prefix, capListFiles)
	a.access.ObserveSuccess(bucket, prefix, capDownload)
	a.access.ObserveError(bucket, prefix, awstest.Denied("S3", "PutObject", "s3:PutObject"))
	a.access.ObserveError(bucket, prefix, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
}

// sceneApp is layoutApp at width x height with the scene called name set up.
func sceneApp(t *testing.T, name string, width, height int) App {
	t.Helper()
	a := layoutApp(width, height)
	layoutSceneNamed(t, name).setup(&a)
	return a
}

func layoutSceneNamed(t *testing.T, name string) layoutScene {
	t.Helper()
	for _, s := range layoutScenes {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("no scene %q", name)
	return layoutScene{}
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

// credentialsScene shows a new user's credentials over the users list.
func credentialsScene(a *App) {
	usersListScene(a)
	step(a, credentialsMsg{username: "editor-jo", accessKeyID: "EXAMPLEKEYID0003", secretKey: "sample-secret-not-a-credential"})
	a.users.creds.savePath = "/home/editor/.s3m/credentials/editor-jo-EXAMPLEKEYID0003.json"
	a.users.creds.pathInput.SetValue(a.users.creds.savePath)
}

// allUsersModes is every usersMode; TestModeListsNameEveryMode keeps it
// complete.
func allUsersModes() []usersMode {
	return []usersMode{usersList, usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview, usersConfirmDelete,
		usersShowCreds, usersDetail, usersDetailPickBucket, usersDetailPickPerm, usersDetailConfirmRemove, usersDetailReview,
		usersKeys, usersKeyReview, usersKeyDelete, usersRefreshPolicies}
}

// allBucketModes is every bucketsMode; TestModeListsNameEveryMode keeps it
// complete.
func allBucketModes() []bucketsMode {
	return []bucketsMode{bucketsList, bucketsCreate, bucketsConfirmDeleteNonEmpty,
		bucketDetail, bucketDetailAddPrefix, bucketDetailAddFolder, bucketDetailConfirm, bucketDetailDeleteFolder,
		bucketDetailDeleteSelection, bucketDetailPickUser, bucketDetailPickPerm, bucketDetailConfirmRemoveUser, bucketsOpenByName}
}

// constsOfType returns the names of the package's constants declared with
// type typeName, including those that inherit it in an iota block.
func constsOfType(t *testing.T, typeName string) []string {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			current := ""
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				if vs.Type != nil {
					current = ""
					if id, ok := vs.Type.(*ast.Ident); ok {
						current = id.Name
					}
				} else if len(vs.Values) > 0 {
					current = ""
				}
				if current == typeName {
					for _, n := range vs.Names {
						names = append(names, n.Name)
					}
				}
			}
		}
	}
	return names
}

// A new mode must join the lists, so the sweeps over every mode reach it.
func TestModeListsNameEveryMode(t *testing.T) {
	for _, c := range []struct {
		typeName string
		listed   int
		distinct int
	}{
		{"usersMode", len(allUsersModes()), len(slices.Compact(slices.Sorted(slices.Values(allUsersModes()))))},
		{"bucketsMode", len(allBucketModes()), len(slices.Compact(slices.Sorted(slices.Values(allBucketModes()))))},
	} {
		declared := constsOfType(t, c.typeName)
		if len(declared) == 0 {
			t.Fatalf("found no %s constants", c.typeName)
		}
		if c.listed != len(declared) || c.distinct != c.listed {
			t.Errorf("all-modes list for %s has %d entries (%d distinct); the package declares %d: %v", c.typeName, c.listed, c.distinct, len(declared), declared)
		}
	}
}
