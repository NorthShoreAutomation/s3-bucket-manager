package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestBucketListChecksListAccessOncePerBucket(t *testing.T) {
	s := newAccessS3()
	s.listErr["denied-bucket"] = awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket")
	a := newAccessApp(t, s, nil)
	a.app.buckets.loading = false
	loaded := bucketsLoadedMsg{request: uint64(a.app.buckets.listLoad), buckets: []bucketItem{
		{name: "open-bucket", region: "us-west-2"}, {name: "denied-bucket", region: "us-east-1"}}}
	cmd := a.step(loaded)
	// While the checks run, the ACCESS column says so.
	if body := a.body(); strings.Count(body, "checking…") != 2 {
		t.Fatalf("pending checks not shown:\n%s", body)
	}
	a.feed(cmd)
	if len(s.listInputs) != 2 {
		t.Fatalf("sent %d list checks, want one per bucket", len(s.listInputs))
	}
	for _, in := range s.listInputs {
		if sdkaws.ToInt32(in.MaxKeys) != 1 || in.EncodingType != s3types.EncodingTypeUrl {
			t.Fatalf("list check = MaxKeys %d, encoding %q", sdkaws.ToInt32(in.MaxKeys), in.EncodingType)
		}
	}
	assertState(t, a.app.access, "open-bucket", "", capListFiles, stateAllowed, sourceProbe)
	assertState(t, a.app.access, "denied-bucket", "", capListFiles, stateDenied, sourceProbe)
	body := a.body()
	for _, want := range []string{"ACCESS", "● can list", "● not permitted"} {
		if !strings.Contains(body, want) {
			t.Fatalf("bucket list missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "checking…") {
		t.Fatalf("finished checks still pending:\n%s", body)
	}
	// Loading the list again checks nothing twice.
	loaded.request = a.app.buckets.listLoad.next()
	a.feed(a.step(loaded))
	if len(s.listInputs) != 2 {
		t.Fatalf("list checks repeated: %d", len(s.listInputs))
	}
	if h, p, d := s.counts(); h+p+d != 0 {
		t.Fatalf("the bucket list probed objects: %d head, %d put, %d delete", h, p, d)
	}
}

func TestChecksRespectNoProbe(t *testing.T) {
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.app.client.DisableProbes()
	a.app.buckets.loading = false
	a.feed(a.step(bucketsLoadedMsg{request: uint64(a.app.buckets.listLoad), buckets: []bucketItem{{name: "bucket-a", region: "us-west-2"}}}))
	if len(s.listInputs) != 0 {
		t.Fatalf("--no-probe still checked the bucket list: %d", len(s.listInputs))
	}
	a.openBucket("bucket-a")
	if h, p, d := s.counts(); h+p+d != 0 {
		t.Fatalf("--no-probe still probed: %d head, %d put, %d delete", h, p, d)
	}
	a.app.buckets.detailTab = 2
	if body := a.body(); !strings.Contains(body, noteChecksOff) {
		t.Fatalf("Details do not say checks are off:\n%s", body)
	}
}

// focusApp opens bucket-a with its root listed: sub/ first, then report.pdf.
func focusApp(t *testing.T, s *accessS3) *accessApp {
	t.Helper()
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	a.step(tea.WindowSizeMsg{Width: 160, Height: 40})
	return a
}

func TestFolderFocusIsCheckedAfterAPauseOnce(t *testing.T) {
	old := focusCheckDelay
	focusCheckDelay = time.Millisecond
	defer func() { focusCheckDelay = old }()
	s := newAccessS3()
	a := focusApp(t, s)
	heads, puts, deletes := s.counts()
	listings := s.listings

	// Move off the folder and back: only the last pause counts.
	a.app.buckets.browse.cursor = 1
	stale := a.step(key("k")) // onto sub/
	a.step(key("j"))
	latest := a.step(key("k"))
	if stale == nil || latest == nil {
		t.Fatal("moving onto a folder must start a pause")
	}
	a.feed(stale)
	if s.listings != listings {
		t.Fatal("a stale pause checked the folder")
	}
	pending := a.step(latest())
	if !a.app.access.view("bucket-a", "sub/", capDownload).checking {
		t.Fatal("the focused folder's checks are not marked pending")
	}
	if body := a.body(); !strings.Contains(body, "checking…") {
		t.Fatalf("Info panel does not show checking…:\n%s", body)
	}
	a.feed(pending)
	if s.listings != listings+1 {
		t.Fatalf("focus check listed %d times, want 1", s.listings-listings)
	}
	if in := s.listInputs[len(s.listInputs)-1]; sdkaws.ToString(in.Prefix) != "sub/" || in.EncodingType != s3types.EncodingTypeUrl {
		t.Fatalf("focus list = prefix %q, encoding %q", sdkaws.ToString(in.Prefix), in.EncodingType)
	}
	if h, p, d := s.counts(); h != heads+1 || p != puts+1 || d != deletes+1 {
		t.Fatalf("focus probes: %d head, %d put, %d delete", h-heads, p-puts, d-deletes)
	}
	if s.heads[len(s.heads)-1] != "sub/report.pdf" {
		t.Fatalf("download probe on %q, want the file the check listed", s.heads[len(s.heads)-1])
	}
	for _, c := range []capability{capListFiles, capDownload, capUpload, capDelete} {
		assertState(t, a.app.access, "bucket-a", "sub/", c, stateAllowed, sourceProbe)
	}
	if body := a.body(); strings.Contains(body, "checking…") {
		t.Fatalf("finished check still pending:\n%s", body)
	}

	// Resting on it again checks nothing twice; nor does opening it.
	a.step(key("j"))
	if cmd := a.step(key("k")); cmd != nil {
		a.feed(cmd)
	}
	a.feed(a.step(key("enter")))
	if h, p, d := s.counts(); h != heads+1 || p != puts+1 || d != deletes+1 {
		t.Fatalf("checks repeated: %d head, %d put, %d delete", h-heads, p-puts, d-deletes)
	}
	// r checks the open folder again.
	a.feed(a.step(key("r")))
	if h, _, _ := s.counts(); h != heads+2 {
		t.Fatalf("r did not check again: %d heads", h-heads)
	}
}

func TestFocusCheckOfADeniedFolderSendsNoProbes(t *testing.T) {
	s := newAccessS3()
	a := focusApp(t, s)
	heads, puts, deletes := s.counts()
	s.listErr["bucket-a"] = awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket")
	a.feed(a.app.buckets.checkFolder(a.app.buckets.currentItem(), "sub/", false, ""))
	if h, p, d := s.counts(); h != heads || p != puts || d != deletes {
		t.Fatal("probes ran after a denied listing")
	}
	assertState(t, a.app.access, "bucket-a", "sub/", capListFiles, stateDenied, sourceProbe)
}

func TestImpossibleChecksSayWhy(t *testing.T) {
	// An empty folder: no file to test Download with, so Upload can't be
	// tested without writing either.
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.step(tea.WindowSizeMsg{Width: 160, Height: 40})
	a.app.buckets.loading = false
	setBuckets(&a.app.buckets, []bucketItem{{name: "bucket-a", region: "us-west-2"}}...)
	a.app.buckets.mode = bucketDetail
	a.app.screen = screenBucketDetail
	a.feed(a.step(browseLoadedMsg{bucket: "bucket-a", items: nil, request: a.app.buckets.browseLoad.next()}))
	a.app.buckets.detailTab = 2
	body := a.body()
	for _, want := range []string{noteNoFile[:20], noteNeedsWriting[:20]} {
		if !strings.Contains(body, want) {
			t.Fatalf("Info panel missing %q:\n%s", want, body)
		}
	}
	// Download denied: Delete can't be tested without writing.
	s2 := newAccessS3()
	s2.headErr = awstest.Err("S3", "HeadObject", 403, "Forbidden", "Forbidden")
	s2.deleteErr = awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	b := newAccessApp(t, s2, nil)
	b.openBucket("bucket-a")
	if v := b.app.access.view("bucket-a", "", capDelete); v.note != noteNeedsWriting {
		t.Fatalf("Delete note = %q", v.note)
	}
}

func TestCheckerRunsAtMostFourAtOnce(t *testing.T) {
	c := newChecker()
	var running, peak atomic.Int32
	release := make(chan struct{})
	releaseAll := closer(t, release)
	started := make(chan struct{}, 10)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		cmd := c.run(func(context.Context) tea.Msg {
			n := running.Add(1)
			started <- struct{}{}
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-release
			running.Add(-1)
			return probeResultMsg{}
		})
		wg.Add(1)
		go func() { defer wg.Done(); cmd() }()
	}
	awaitN(t, started, checkConcurrency) // the first four hold their slots
	select {
	case <-started:
		t.Fatal("a fifth check started while four were running")
	case <-time.After(20 * time.Millisecond):
	}
	releaseAll()
	wg.Wait()
	if p := peak.Load(); p != checkConcurrency || checkConcurrency != 4 {
		t.Fatalf("peak concurrency = %d, want 4", p)
	}
}

func TestProfileSwitchCancelsWaitingChecks(t *testing.T) {
	c := newChecker()
	block := make(chan struct{})
	unblock := closer(t, block)
	started := make(chan struct{}, checkConcurrency)
	for i := 0; i < checkConcurrency; i++ {
		go c.run(func(context.Context) tea.Msg { started <- struct{}{}; <-block; return nil })()
	}
	awaitN(t, started, checkConcurrency) // every slot is taken
	ran := false
	waiting := c.run(func(context.Context) tea.Msg { ran = true; return probeResultMsg{} })
	done := make(chan tea.Msg)
	go func() { done <- waiting() }()
	c.stop()
	select {
	case msg := <-done:
		if msg != nil || ran {
			t.Fatal("a cancelled check still ran or answered")
		}
	case <-time.After(time.Second):
		t.Fatal("a waiting check did not stop")
	}
	unblock()

	// An answer from the old session is dropped by the session stamp.
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	old := a.app.session
	a.app.session++
	a.step(sessionMsg{session: old, msg: listCheckMsg{bucket: "b", outcome: probeOutcome{ran: true, allowed: true, known: true}}})
	if st := a.app.access.lookup("b", "", capListFiles).state; st != stateUnknown {
		t.Fatal("an old session's check reached the new record")
	}
}

// The bucket-list check is bounded: only the rows on screen plus one page
// are checked up front, and more as they scroll into view. Review: #101
// comment 4785344374.
func TestBucketListChecksOnlyVisibleRowsPlusAPage(t *testing.T) {
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.app.buckets.loading = false
	items := make([]bucketItem, 500)
	for i := range items {
		items[i] = bucketItem{name: fmt.Sprintf("example-bucket-%03d", i), region: "us-east-1"}
	}
	a.feed(a.step(bucketsLoadedMsg{request: uint64(a.app.buckets.listLoad), buckets: items}))
	rows := a.app.buckets.visibleRows()
	if got := len(s.listInputs); got == 0 || got > 2*rows {
		t.Fatalf("sent %d list checks up front for %d visible rows, want at most %d", got, rows, 2*rows)
	}
	checked := func(name string) bool {
		return a.app.access.isClaimed(name, "", capListFiles)
	}
	if !checked("example-bucket-000") || checked("example-bucket-499") {
		t.Fatal("checked the wrong rows up front")
	}
	// The end of the list is checked once it scrolls into view.
	before := len(s.listInputs)
	a.feed(a.step(key("end")))
	if !checked("example-bucket-499") || len(s.listInputs) > before+2*rows {
		t.Fatalf("End: last row checked %v, %d more checks", checked("example-bucket-499"), len(s.listInputs)-before)
	}
	if body := a.body(); strings.Contains(body, "checking…") {
		t.Fatalf("finished checks still pending:\n%s", body)
	}
	// A taller terminal checks the rows it brings on screen.
	a.feed(a.step(key("home")))
	before = len(s.listInputs)
	a.feed(a.step(tea.WindowSizeMsg{Width: 100, Height: 100}))
	if tall := a.app.buckets.visibleRows(); !checked(fmt.Sprintf("example-bucket-%03d", tall-1)) || len(s.listInputs) == before {
		t.Fatalf("resize to %d rows checked %d more", tall, len(s.listInputs)-before)
	}
	// Rows never scrolled past stay unchecked.
	if checked("example-bucket-300") {
		t.Fatal("checked a row that never came into view")
	}
}

func manyBuckets(t *testing.T, n int) (*accessApp, *accessS3) {
	t.Helper()
	s := newAccessS3()
	a := newAccessApp(t, s, nil)
	a.app.buckets.loading = false
	items := make([]bucketItem, n)
	for i := range items {
		items[i] = bucketItem{name: fmt.Sprintf("example-bucket-%03d", i), region: "us-east-1"}
	}
	a.feed(a.step(bucketsLoadedMsg{request: uint64(a.app.buckets.listLoad), buckets: items}))
	return a, s
}

func assertVisibleRowsClaimed(t *testing.T, a *accessApp, when string) {
	t.Helper()
	m := a.app.buckets
	start, end := m.list.window(len(m.items), m.visibleRows())
	for _, b := range m.items[start:end] {
		if !a.app.access.isClaimed(b.name, "", capListFiles) {
			t.Fatalf("%s: visible row %q was never checked", when, b.name)
		}
	}
}

// Every way back to the bucket list checks the rows it shows: leaving a
// bucket opened from far down a filtered list, and Esc out of a filter.
// Review: #101 comment 4785344374 (follow-up).
func TestReturningToTheBucketListChecksVisibleRows(t *testing.T) {
	old := focusCheckDelay
	focusCheckDelay = time.Millisecond
	defer func() { focusCheckDelay = old }()

	a, _ := manyBuckets(t, 500)
	a.feed(a.step(key("/")))
	for _, r := range "499" {
		a.feed(a.step(key(string(r))))
	}
	a.feed(a.step(key("enter")))
	a.feed(a.step(key("enter")))
	if a.app.buckets.mode != bucketDetail {
		t.Fatalf("did not open the bucket: mode %d", a.app.buckets.mode)
	}
	a.feed(a.step(key("esc")))
	assertVisibleRowsClaimed(t, a, "after leaving a bucket")

	b, _ := manyBuckets(t, 500)
	b.feed(b.step(key("/")))
	b.feed(b.step(key("1")))
	for range 80 {
		b.feed(b.step(key("down")))
	}
	b.feed(b.step(key("esc")))
	assertVisibleRowsClaimed(t, b, "after Esc out of the filter")
}

// Typing a bucket filter checks only where the typing pauses, not every
// intermediate result. Review: #101 comment 4785344374 (follow-up).
func TestQuickFilterChangesAreDebounced(t *testing.T) {
	old := focusCheckDelay
	focusCheckDelay = time.Millisecond
	defer func() { focusCheckDelay = old }()
	a, s := manyBuckets(t, 500)
	before := len(s.listInputs)
	a.feed(a.step(key("/")))
	var cmds []tea.Cmd
	for i, r := range "0123456789" {
		cmds = append(cmds, a.step(key(string(r))))
		if i < 9 {
			cmds = append(cmds, a.step(key("backspace")))
		}
	}
	for _, cmd := range cmds {
		a.feed(cmd)
	}
	rows := a.app.buckets.visibleRows()
	if sent := len(s.listInputs) - before; sent > 2*rows {
		t.Fatalf("10 quick filter changes sent %d checks, want at most %d", sent, 2*rows)
	}
	assertVisibleRowsClaimed(t, a, "after the typing paused")
}

// A filter pause that ends while Users is showing still checks the rows the
// filter shows: it is routed to the bucket list whatever screen is up.
func TestFilterPauseEndingOnUsersStillChecks(t *testing.T) {
	old := focusCheckDelay
	focusCheckDelay = time.Millisecond
	defer func() { focusCheckDelay = old }()
	a, _ := manyBuckets(t, 500)
	a.feed(a.step(key("/")))
	pause := a.step(key("7"))
	a.feed(a.step(key("enter")))
	a.app.screen = screenUsers
	a.feed(pause)
	a.app.screen = screenBuckets
	assertVisibleRowsClaimed(t, a, "after a pause that ended on Users")
}
