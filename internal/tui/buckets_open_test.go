package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// The open bucket is its own value: the fallback list may be rebuilt while
// a bucket is open without changing which bucket the detail view shows.
func TestFallbackListRebuildsUnderAnOpenBucket(t *testing.T) {
	// A client that can look up regions, so the rebuild would start work
	// if it did not wait for the bucket to be left.
	m := newBucketsModel(&awsClient.Client{S3: newAccessS3()})
	m.width, m.height = 100, 30
	m.loading = false
	m.listDenied = true
	openTestBucket(&m, bucketItem{name: "example-bucket", region: "us-west-2", created: "2026-01-02"})
	m.recent = []recentBucket{{Name: "demo-media-archive"}, {Name: "example-bucket", Region: "us-west-2"}}
	m, cmd := m.update(recentLoadedMsg{buckets: m.recent})
	if cmd != nil {
		t.Fatal("the list's checks started while a bucket is open")
	}
	if len(m.items) != 2 || m.open.bucket.name != "example-bucket" || m.open.bucket.created != "2026-01-02" {
		t.Fatalf("rebuild changed the open bucket: items %v, open %+v", m.items, m.open.bucket)
	}
	if view := ansi.Strip(m.view()); !strings.Contains(view, "example-bucket") || strings.Contains(view, "demo-media-archive") {
		t.Fatalf("detail view lost the open bucket:\n%s", view)
	}
	m, cmd = m.leaveBucket()
	if m.mode != bucketsList || m.cursorItem().name != "example-bucket" {
		t.Fatalf("leaving focused %q, want the bucket just left", m.cursorItem().name)
	}
	if cmd == nil {
		t.Fatal("leaving did not start the list's region lookups")
	}
}

// A list load that arrives after a bucket was opened by name no longer
// swaps the open bucket for another one.
func TestListLoadKeepsTheBucketOpenedByName(t *testing.T) {
	m := newBucketsModel(nil)
	openTestBucket(&m, bucketItem{name: "example-bucket", region: "us-west-2"})
	m, _ = m.update(bucketsLoadedMsg{buckets: []bucketItem{{name: "demo-media-archive"}}, request: m.listLoad.next()})
	if len(m.items) != 1 {
		t.Fatal("the list did not load")
	}
	if m.open.bucket.name != "example-bucket" || m.currentBucketName() != "example-bucket" {
		t.Fatalf("open bucket is %q", m.currentBucketName())
	}
}

// Leaving a bucket keeps what was learnt about it as its list row, in the
// unfiltered list too, so a filter does not bring back an older row.
func TestLeavingWritesTheBucketBackToItsRow(t *testing.T) {
	m := newBucketsModel(nil)
	m.loading = false
	setBuckets(&m, bucketItem{name: "demo-media-archive"}, bucketItem{name: "example-bucket"})
	m.list.cursor = 1
	openListed(&m)
	openItem(&m).objects = 42
	m, _ = m.leaveBucket()
	if got := m.cursorItem(); got.name != "example-bucket" || got.objects != 42 {
		t.Fatalf("list row after leaving: %+v", got)
	}
	if m.fullBuckets[1].objects != 42 {
		t.Fatalf("unfiltered row after leaving: %+v", m.fullBuckets[1])
	}
	m, _ = m.update(key("/"))
	for _, r := range "example" {
		m, _ = m.update(key(string(r)))
	}
	if len(m.items) != 1 || m.items[0].objects != 42 {
		t.Fatalf("filtered list rebuilt from an older row: %+v", m.items)
	}
}

// Statistics and a region resolved while a bucket is open reach the open
// bucket: a fallback bucket opened before its region resolved gets it.
func TestStatsAndRegionReachTheOpenBucket(t *testing.T) {
	m := newBucketsModel(nil)
	m.loading = false
	openTestBucket(&m, bucketItem{name: "example-bucket"})
	m, _ = m.update(bucketStatsMsg{name: "example-bucket", objects: 7, sizeBytes: 1024, known: true})
	if b := m.open.bucket; b.objects != 7 || b.sizeBytes != 1024 || !b.statsKnown || !b.statsChecked {
		t.Fatalf("stats did not reach the open bucket: %+v", b)
	}
	m, _ = m.update(bucketRegionMsg{name: "example-bucket", region: "us-west-2"})
	if m.open.bucket.region != "us-west-2" {
		t.Fatalf("region did not reach the open bucket: %q", m.open.bucket.region)
	}
}

// Each bucket opens on a fresh Files tab: nothing of the last folder or
// the positions to return to is kept.
func TestEachBucketOpensOnAFreshFileBrowser(t *testing.T) {
	m := newBucketsModel(nil)
	m.loading = false
	setBuckets(&m, bucketItem{name: "demo-media-archive"}, bucketItem{name: "example-bucket"})
	m.files = fileBrowser{prefix: "clients/acme/", parentPositions: map[string]browsePosition{"": {key: "clients/"}}, pendingKey: "clients/", selected: map[string]bool{"x": true}}
	m, _ = m.openBucketNamed("example-bucket")
	if m.files.prefix != "" || m.files.parentPositions != nil || m.files.pendingKey != "" || m.files.selected != nil {
		t.Fatalf("opening kept the last file browser: %+v", m.files)
	}
	m.files.prefix = "clients/"
	m.files.parentPositions = map[string]browsePosition{"": {key: "clients/"}}
	m, _ = m.leaveBucket()
	if m.files.prefix != "" || m.files.parentPositions != nil {
		t.Fatalf("leaving kept the file browser: %+v", m.files)
	}
}

// Esc back to a parent folder puts the cursor on the folder just left,
// even when the parent's listing changed meanwhile.
func TestEscRestoresTheParentCursor(t *testing.T) {
	m := newBucketsModel(nil)
	m.loading = false
	m.width, m.height = 100, 30
	openTestBucket(&m, bucketItem{name: "example-bucket", region: "us-west-2"})
	setBrowse(&m, awsClient.BrowseItem{Name: "archive/", Key: "archive/", IsFolder: true}, awsClient.BrowseItem{Name: "clients/", Key: "clients/", IsFolder: true}, awsClient.BrowseItem{Name: "notes.txt", Key: "notes.txt"})
	m.files.list.cursor = 1
	m, _ = m.update(key("enter"))
	if m.files.prefix != "clients/" {
		t.Fatalf("enter went to %q", m.files.prefix)
	}
	m, _ = m.update(browseLoadedMsg{bucket: "example-bucket", prefix: "clients/", request: uint64(m.files.load), items: []awsClient.BrowseItem{{Name: "acme/", Key: "clients/acme/", IsFolder: true}}})
	m, _ = m.update(key("esc"))
	if m.files.prefix != "" {
		t.Fatalf("esc went to %q", m.files.prefix)
	}
	// A folder was added before clients/ meanwhile.
	root := []awsClient.BrowseItem{{Name: "archive/", Key: "archive/", IsFolder: true}, {Name: "bids/", Key: "bids/", IsFolder: true}, {Name: "clients/", Key: "clients/", IsFolder: true}}
	m, _ = m.update(browseLoadedMsg{bucket: "example-bucket", prefix: "", request: uint64(m.files.load), items: root})
	if m.files.list.cursor != 2 {
		t.Fatalf("cursor is on %d, want clients/ at 2", m.files.list.cursor)
	}
}
