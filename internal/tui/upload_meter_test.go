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

// pauseURLUpload is pauseUpload for an upload from a URL, whose meter
// reads the part size and source end from the progress snapshot.
func pauseURLUpload(r *rateMeter, p transferProgress) {
	t0 := time.Now()
	r.observeSource(p, t0.Add(250*time.Millisecond))
	r.observeSource(p, t0.Add(stallAfter+5*time.Second))
}

// startURLUpload starts a reviewed 160 MiB upload from a URL and returns
// its popup.
func startURLUpload(t *testing.T, a *App) *urlUploadModel {
	t.Helper()
	const url = "https://media.example.com/exports/a.zip"
	urlScene(a, url)
	const mib = 1 << 20
	step(a, urlUploadResolvedMsg{ID: urlUploadPopup(a.buckets).id, resolved: httpcopy.Resolved{URL: url, Key: "clients/acme/a.zip", BytesTotal: 160 * mib}})
	step(a, key("enter"))
	u := urlUploadPopup(a.buckets)
	if u == nil || u.phase != urlUploadPhaseProgress {
		t.Fatalf("the URL upload did not start:\n%s", ansi.Strip(a.View()))
	}
	return u
}

// The same for an upload from a URL that has read a whole part: the
// uploader is sending it, so the pause is "sending…".
func TestURLUploadPauseShowsSending(t *testing.T) {
	a := layoutApp(100, 30)
	u := startURLUpload(t, &a)
	const mib = 1 << 20
	p := transferProgress{done: 128 * mib, total: 160 * mib, partSize: 64 * mib, phase: "uploading", key: "clients/acme/a.zip"}
	u.snap.store(p)
	pauseURLUpload(&u.meter, p)
	assertSending(t, a.View())
}

// An upload from a URL whose source stops in the middle of a part is
// waiting for the source, not sending: it says the source stalled (#114).
func TestURLUploadSourceStallMidPartShowsSourceStalled(t *testing.T) {
	a := layoutApp(100, 30)
	u := startURLUpload(t, &a)
	const mib = 1 << 20
	p := transferProgress{done: 100 * mib, total: 160 * mib, partSize: 64 * mib, phase: "uploading", key: "clients/acme/a.zip"}
	u.snap.store(p)
	pauseURLUpload(&u.meter, p)
	plain := ansi.Strip(a.View())
	if !strings.Contains(plain, "source stalled") || strings.Contains(plain, "sending…") {
		t.Fatalf("a URL upload whose source stopped mid-part must show source stalled:\n%s", plain)
	}
}

// The URL upload meter, tick by tick: a short pause mid-part keeps the
// speed, a long one is a source stall, and bytes moving again bring the
// speed back. A pause at a part boundary, or once the source has ended
// mid-part (the last part, of a size not known up front), is sending.
func TestURLUploadMeterTellsSourceStallFromSending(t *testing.T) {
	const mib = 1 << 20
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	p := transferProgress{done: 10 * mib, total: 160 * mib, partSize: 64 * mib}

	r := newUploadMeter(t0)
	r.observeSource(p, at(time.Second))
	r.observeSource(p, at(2*time.Second))
	if got := r.pace(p); !strings.Contains(got, "ETA") {
		t.Fatalf("pace one quiet second into a part = %q, want speed and ETA", got)
	}
	r.observeSource(p, at(time.Second+stallAfter))
	if got := r.pace(p); got != "source stalled" {
		t.Fatalf("pace %v without source bytes mid-part = %q, want source stalled", stallAfter, got)
	}
	p.done = 20 * mib
	r.observeSource(p, at(2*time.Second+stallAfter))
	if got := r.pace(p); !strings.Contains(got, "ETA") {
		t.Fatalf("pace after source bytes moved again = %q", got)
	}

	p.done = 64 * mib // a whole part read
	r.observeSource(p, at(3*time.Second+stallAfter))
	r.observeSource(p, at(3*time.Second+3*stallAfter))
	if got := r.pace(p); got != "sending…" {
		t.Fatalf("pace paused at a part boundary = %q, want sending…", got)
	}

	q := transferProgress{done: 10 * mib, total: -1, partSize: 256 * mib}
	r = newUploadMeter(t0)
	r.observeSource(q, at(time.Second))
	q.sourceDone = true
	r.observeSource(q, at(time.Second+2*stallAfter))
	if got := r.pace(q); got != "sending…" {
		t.Fatalf("pace after the source ended mid-part = %q, want sending…", got)
	}
}
