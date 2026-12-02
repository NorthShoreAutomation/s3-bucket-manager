package tui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/safetext"
)

// hostileText carries every rune class an object key, a server file name,
// a profile name or an error message could use to drive the terminal:
// ESC, a CSI clear screen, an OSC 52 clipboard write ended by BEL, CR, LF,
// the C1 CSI, a right-to-left override and a direction isolate. "notes"
// and "INJ" sit either side of the LF so a raw newline can be detected.
var hostileText = "ev\x1b[2J\x1b]52;c;ZXZpbA==\x07il\rnotes\nINJ" + string(rune(0x9b)) + "2J" + string(rune(0x202e)) + "txt" + string(rune(0x2066)) + ".sh"

func hostile(s string) string { return s + "-" + hostileText }

var sgrPattern = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// assertNoHostileRunes fails when view holds a rune that drives the
// terminal, other than s3m's own colour codes and line breaks, or when a
// raw newline from external text split a line.
func assertNoHostileRunes(t *testing.T, view string) {
	t.Helper()
	plain := sgrPattern.ReplaceAllString(view, "")
	for i, r := range plain {
		if r != '\n' && safetext.Unsafe(r) {
			start := max(0, i-40)
			t.Fatalf("render contains %U near %q", r, plain[start:min(len(plain), i+40)])
		}
	}
	lines := strings.Split(plain, "\n")
	trimRight := func(s string) string { return strings.TrimRight(s, " │╮╯─") }
	trimLeft := func(s string) string { return strings.TrimLeft(s, " │╭╰─▸●") }
	for i := 0; i+1 < len(lines); i++ {
		if strings.HasSuffix(trimRight(lines[i]), "notes") && strings.HasPrefix(trimLeft(lines[i+1]), "INJ") {
			t.Fatalf("external newline split line %d:\n%s\n%s", i, lines[i], lines[i+1])
		}
	}
}

// hostileError is an error whose text is hostile, as an S3 error quoting
// a key would be. errorLine folds whitespace, so its newline may become a
// space and wrap there; it uses ERR instead of INJ to keep the newline
// check for names, which are never folded.
func hostileError() error {
	return errors.New("could not open " + strings.ReplaceAll(hostileText, "INJ", "ERR"))
}

// hostilize replaces every external string the screens show with a hostile
// one: bucket, prefix, object names, users, keys, profile, recent buckets,
// error text and status messages.
func hostilize(a *App) {
	if a.client != nil {
		a.client = &aws.Client{Profile: hostile("profile"), Region: a.client.Region, Account: a.client.Account,
			CallerARN: "arn:aws:iam::000000000000:user/" + hostile("caller")}
	}
	b := &a.buckets
	for i := range b.items {
		b.items[i].name = hostile(b.items[i].name)
		b.items[i].region = hostile("region")
		b.items[i].access = hostile("level")
	}
	b.fullBuckets = append([]bucketItem(nil), b.items...)
	b.browsePrefix = hostile("folder") + "/" + hostile("sub") + "/"
	for i := range b.browseItems {
		name := hostile(b.browseItems[i].Name)
		b.browseItems[i].Name = name
		b.browseItems[i].Key = b.browsePrefix + name
	}
	b.fullBrowse = append([]aws.BrowseItem(nil), b.browseItems...)
	for i := range b.prefixes {
		b.prefixes[i].prefix = hostile(b.prefixes[i].prefix) + "/"
	}
	for i := range b.bucketUsers {
		b.bucketUsers[i].username = hostile(b.bucketUsers[i].username)
	}
	for i := range b.availableUsers {
		b.availableUsers[i].name = hostile(b.availableUsers[i].name)
	}
	for i := range b.ownBuckets {
		b.ownBuckets[i].Bucket = hostile(b.ownBuckets[i].Bucket)
	}
	for i := range b.recent {
		b.recent[i].Name = hostile(b.recent[i].Name)
	}
	b.folderDeleteKey = b.browsePrefix + hostile("old") + "/"
	b.pendingUser = hostile("pending")
	b.confirmAction = "Review changes to " + hostileText
	b.message = hostile("message")
	b.detailMessage = hostile("detail message")
	b.deleteProgress = hostile("progress")
	b.listNote = hostile("note")
	b.policyNote = hostile("policy note")
	b.filePanelNote = hostile("file note")
	b.transferLabel = hostile("Uploading")
	b.setError("other", hostileError())
	u := &a.users
	for i := range u.items {
		u.items[i].name = hostile(u.items[i].name)
	}
	u.detailUser = hostile("user")
	u.deleteUser = hostile("user")
	u.pendingBucket = hostile("bucket")
	for i := range u.detailAccess {
		u.detailAccess[i].Bucket = hostile(u.detailAccess[i].Bucket)
	}
	for i := range u.availableBuckets {
		u.availableBuckets[i].name = hostile(u.availableBuckets[i].name)
	}
	for i := range u.keys {
		u.keys[i].AccessKeyID = hostile(u.keys[i].AccessKeyID)
		u.keys[i].UserName = hostile("user")
		u.keys[i].Status = hostile("Active")
	}
	u.keyTarget.AccessKeyID = hostile("key")
	u.message = hostile("users message")
	u.detailMessage = hostile("users detail")
	if a.profiles != nil {
		for i, n := range a.profiles.names {
			h := hostile(n)
			a.profiles.names[i] = h
			if o, ok := a.profiles.ident[n]; ok {
				o.identity = hostile(o.identity)
				a.profiles.ident[h] = o
			}
			if a.profiles.current == n {
				a.profiles.current = h
			}
		}
		a.profiles.switching = hostile("switching")
	}
}

// Every layout scene and every screen fixture, filled with hostile names,
// renders without a rune that could drive the terminal. The check runs on
// the frame before the final backstop, so the screens themselves must
// show external text through clean.
func TestHostileNamesNeverReachTheTerminal(t *testing.T) {
	for _, size := range [][2]int{{70, 20}, {160, 45}} {
		for _, scene := range layoutScenes {
			t.Run(fmt.Sprintf("%dx%d/scene-%s", size[0], size[1], scene.name), func(t *testing.T) {
				a := layoutApp(size[0], size[1])
				scene.setup(&a)
				hostilize(&a)
				assertNoHostileRunes(t, a.render())
				a.buckets.detailTab = 1
				assertNoHostileRunes(t, a.render())
				a.buckets.detailTab = 2
				assertNoHostileRunes(t, a.render())
			})
		}
		for _, mode := range []usersMode{usersList, usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview, usersConfirmDelete,
			usersShowCreds, usersDetail, usersDetailPickBucket, usersDetailPickPerm, usersDetailConfirmRemove, usersDetailReview,
			usersKeys, usersKeyReview, usersKeyDelete, usersRefreshPolicies} {
			t.Run(fmt.Sprintf("%dx%d/users-%d", size[0], size[1], mode), func(t *testing.T) {
				a := screenFixture(size[0], size[1])
				a.screen = screenUsers
				a.users.mode = mode
				a.users.creds = newCredentials(hostile("user"), hostile("KEY"), "sample-secret-not-a-credential")
				hostilize(&a)
				assertNoHostileRunes(t, a.render())
			})
		}
		for _, mode := range []bucketsMode{bucketsList, bucketsCreate, bucketsTypeDelete, bucketsConfirmDelete, bucketsConfirmDeleteNonEmpty,
			bucketDetail, bucketDetailAddPrefix, bucketDetailAddFolder, bucketDetailConfirm, bucketDetailDeleteFolder,
			bucketDetailDeleteSelection, bucketDetailPickUser, bucketDetailPickPerm, bucketDetailConfirmRemoveUser, bucketsOpenByName} {
			for tab := 0; tab < 3; tab++ {
				t.Run(fmt.Sprintf("%dx%d/buckets-%d-%d", size[0], size[1], mode, tab), func(t *testing.T) {
					a := screenFixture(size[0], size[1])
					a.buckets.mode = mode
					a.buckets.detailTab = tab
					hostilize(&a)
					a.buckets.setError("open", hostileError())
					assertNoHostileRunes(t, a.render())
				})
			}
		}
		t.Run(fmt.Sprintf("%dx%d/overlays", size[0], size[1]), func(t *testing.T) {
			base := func() App {
				a := screenFixture(size[0], size[1])
				a.buckets.mode = bucketDetail
				hostilize(&a)
				return a
			}
			a := base()
			item := a.buckets.browseItems[0]
			a.buckets.filePanel = &item
			assertNoHostileRunes(t, a.render())

			a = base()
			a.buckets.uploadChooser = true
			assertNoHostileRunes(t, a.render())

			a = base()
			a.buckets.browseCursor = 0
			step(&a, key("i"))
			assertNoHostileRunes(t, a.render())

			a = base()
			a.buckets.inspectTitle, a.buckets.inspectText = "Error details", errorDetails(hostileError())
			assertNoHostileRunes(t, a.render())

			a = base()
			a.popup = &failurePopup{title: "Deletion stopped partway", err: hostileError(), lines: []string{"Not done: " + errorLine(hostileError())}}
			assertNoHostileRunes(t, a.render())
			a.popup = popupFor(&aws.PartialUserDeletionError{Username: hostileText, Step: "x", Err: hostileError()}, true)
			assertNoHostileRunes(t, a.render())
			a.popup.details = true
			assertNoHostileRunes(t, a.render())

			for _, phase := range []urlUploadPhase{urlUploadPhaseInput, urlUploadPhaseResolve, urlUploadPhaseReview, urlUploadPhaseProgress} {
				a = base()
				m := newURLUpload(nil, a.buckets.currentBucketName(), "us-west-2", a.buckets.browsePrefix)
				m.width = size[0]
				m.phase = phase
				m.resolved = httpcopy.Resolved{URL: "https://example.com/" + hostileText, Key: hostile("upload"), BytesTotal: 1024}
				m.inputError, m.inputErr = hostileText, hostileError()
				m.denial = hostileText
				m.lastSnap = &progressSnapshot{phase: "uploading", key: hostile("upload"), done: 1, total: 2}
				a.buckets.urlUpload = &m
				assertNoHostileRunes(t, a.render())
			}

			for _, stage := range []shareStage{shareChoose, shareCustom, shareReview, sharePreparing, shareShorter, shareGenerating, shareResult, shareLink} {
				a = base()
				m := newShare(nil, a.buckets.currentBucketName(), a.buckets.browsePrefix+hostile("share"), "us-west-2")
				m.stage = stage
				m.plan = &aws.PresignedDownloadPlan{AvailableDuration: 30 * time.Minute}
				m.result = aws.PresignedDownload{URL: "https://example.com/x", EffectiveDuration: time.Hour}
				m.err, m.errText = hostileError(), errorLine(hostileError())
				a.buckets.share = &m
				assertNoHostileRunes(t, a.render())
			}

			for _, upload := range []bool{true, false} {
				a = base()
				r := &transferReview{upload: upload, source: "/tmp/" + hostileText, key: a.buckets.browsePrefix + hostile("file"), name: hostile("file"), checked: true, err: hostileError()}
				if !upload {
					// A download suggests a local name from the key.
					next, _ := a.buckets.prepareDownload(aws.BrowseItem{Name: hostile("file"), Key: a.buckets.browsePrefix + hostile("file")})
					r.path = next.transferReview.path
				}
				a.buckets.transferReview = r
				assertNoHostileRunes(t, a.render())
			}

			a = base()
			a.buckets.showFilePicker = true
			a.buckets.filePicker = filePickerModel{path: "/example/" + hostileText, width: size[0], height: size[1] - 7,
				items: []localFileItem{{name: hostile("local")}}, allItems: []localFileItem{{name: hostile("local")}}}
			assertNoHostileRunes(t, a.render())
		})
	}
}

// The final backstop escapes anything a screen missed.
func TestViewBackstopEscapesMissedText(t *testing.T) {
	a := screenFixture(80, 24)
	a.buckets.mode = bucketsList
	a.buckets.items = []bucketItem{{name: "x"}}
	view := a.View()
	assertNoHostileRunes(t, view)
	if got := safetext.Terminal("a\x1b]0;t\x07b"); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("backstop kept an OSC: %q", got)
	}
}
