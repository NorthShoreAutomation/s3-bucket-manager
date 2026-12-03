package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The open bucket is its own value: the fallback list may be rebuilt while
// a bucket is open without changing which bucket the detail view shows.
func TestFallbackListRebuildsUnderAnOpenBucket(t *testing.T) {
	m := newBucketsModel(nil)
	m.width, m.height = 100, 30
	m.loading = false
	m.listDenied = true
	openTestBucket(&m, bucketItem{name: "example-bucket", region: "us-west-2", created: "2026-01-02"})
	m.recent = []recentBucket{{Name: "demo-media-archive", Region: "us-east-1"}, {Name: "example-bucket", Region: "us-west-2"}}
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
	m, _ = m.leaveBucket()
	if m.mode != bucketsList || m.cursorItem().name != "example-bucket" {
		t.Fatalf("leaving focused %q, want the bucket just left", m.cursorItem().name)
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
