package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/httpcopy"
)

// pauseUpload stands in for the transfer ticks of an upload whose reads
// stop while a part is sent: bytes move once, then nothing for longer
// than stallAfter.
func pauseUpload(r *rateMeter, done int64) {
	t0 := time.Now()
	r.observe(done, t0.Add(250*time.Millisecond))
	r.observe(done, t0.Add(stallAfter+5*time.Second))
}

// assertSending checks an upload's progress says "sending…" and never
// "stalled" while its read progress pauses.
func assertSending(t *testing.T, view string) {
	t.Helper()
	plain := ansi.Strip(view)
	if !strings.Contains(plain, "sending…") || strings.Contains(plain, "stalled") {
		t.Fatalf("a paused upload must show sending…, not stalled:\n%s", plain)
	}
}

// A bucket upload started from its review measures with the upload
// meter: a pause in read progress is a part being sent, never a stall.
func TestBucketUploadPauseShowsSending(t *testing.T) {
	a := layoutApp(100, 30)
	transferScene(&a, false)
	step(&a, key("enter"))
	if !a.buckets.transfer.active() || !strings.HasPrefix(a.buckets.transfer.label, "Uploading") {
		t.Fatalf("the reviewed upload did not start:\n%s", ansi.Strip(a.View()))
	}
	const mib = 1 << 20
	a.buckets.transfer.snap.store(transferProgress{done: 40 * mib, total: 128 * mib})
	pauseUpload(&a.buckets.transfer.meter, 40*mib)
	assertSending(t, a.View())
}

// The same for an upload from a URL: its progress counts bytes read too.
func TestURLUploadPauseShowsSending(t *testing.T) {
	a := layoutApp(100, 30)
	const url = "https://media.example.com/exports/a.zip"
	urlScene(&a, url)
	const mib = 1 << 20
	step(&a, urlUploadResolvedMsg{ID: urlUploadPopup(a.buckets).id, resolved: httpcopy.Resolved{URL: url, Key: "clients/acme/a.zip", BytesTotal: 128 * mib}})
	step(&a, key("enter"))
	u := urlUploadPopup(a.buckets)
	if u == nil || u.phase != urlUploadPhaseProgress {
		t.Fatalf("the URL upload did not start:\n%s", ansi.Strip(a.View()))
	}
	u.snap.store(transferProgress{done: 40 * mib, total: 128 * mib, phase: "uploading", key: "clients/acme/a.zip"})
	pauseUpload(&u.meter, 40*mib)
	assertSending(t, a.View())
}
