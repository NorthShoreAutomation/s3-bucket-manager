package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/httpcopy"
)

// TestURLUploadInputViewRendersCleanly ensures the input-phase view renders
// without panicking and includes expected content.
func TestURLUploadInputViewRendersCleanly(t *testing.T) {
	m := newURLUpload(nil, "my-bucket", "us-east-1", "uploads/")
	v := m.View()
	if !strings.Contains(v, "Enter") {
		t.Fatalf("expected help text in input view, got:\n%s", v)
	}
	if !strings.Contains(v, "cancel") {
		t.Fatalf("expected cancel hint in input view, got:\n%s", v)
	}
	if !strings.Contains(v, "my-bucket") {
		t.Fatalf("expected bucket name in breadcrumb, got:\n%s", v)
	}
}

// TestURLUploadEscInInputPhaseEmitsCancelled ensures the Esc handler emits
// urlUploadErrMsg with "cancelled" in the error text.
func TestURLUploadEscInInputPhaseEmitsCancelled(t *testing.T) {
	m := newURLUpload(nil, "my-bucket", "us-east-1", "")

	_, cmd := m.updateInput(key("esc"))
	if cmd == nil {
		t.Fatal("expected a command from Esc keystroke")
	}
	result := cmd()
	errResult, ok := result.(urlUploadErrMsg)
	if !ok {
		t.Fatalf("expected urlUploadErrMsg, got %T", result)
	}
	if !strings.Contains(errResult.Err.Error(), "cancelled") {
		t.Fatalf("expected 'cancelled' in error, got: %v", errResult.Err)
	}
}

// TestURLUploadEnterWithEmptyURLIsNoop ensures pressing Enter with no URL
// does not advance to the progress phase.
func TestURLUploadEnterWithEmptyURLIsNoop(t *testing.T) {
	m := newURLUpload(nil, "my-bucket", "us-east-1", "")

	updated, _ := m.updateInput(key("enter"))
	if updated.phase != urlUploadPhaseInput {
		t.Fatalf("expected phase to remain input, got %d", updated.phase)
	}
}

// TestURLUploadTabSwitchesActiveInput verifies Tab cycles between the two inputs.
func TestURLUploadTabSwitchesActiveInput(t *testing.T) {
	m := newURLUpload(nil, "my-bucket", "us-east-1", "")
	if m.activeInput != 0 {
		t.Fatal("expected URL input (0) to be active initially")
	}

	updated, _ := m.updateInput(key("tab"))
	if updated.activeInput != 1 {
		t.Fatalf("expected key input (1) active after tab, got %d", updated.activeInput)
	}

	updated2, _ := updated.updateInput(key("tab"))
	if updated2.activeInput != 0 {
		t.Fatalf("expected URL input (0) active after second tab, got %d", updated2.activeInput)
	}
}

// TestURLUploadStatusLineUsesCurrentRate verifies the status line renders the
// cached tick rate and derived ETA, rather than recomputing from zero deltas at
// view time.
func TestURLUploadStatusLineUsesCurrentRate(t *testing.T) {
	m := newURLUpload(nil, "my-bucket", "us-east-1", "")
	m.meter.rate = 2 * (1 << 20) // 2.0 MiB/s

	line := m.statusLine(&transferProgress{
		done:  4 * (1 << 20),
		total: 10 * (1 << 20),
	})

	if !strings.Contains(line, "2.0 MiB/s") {
		t.Fatalf("expected rendered rate in status line, got: %s", line)
	}
	if !strings.Contains(line, "ETA 3s") {
		t.Fatalf("expected ETA in status line, got: %s", line)
	}
}

func TestAppCtrlCCancelsURLUploadInsteadOfQuitting(t *testing.T) {
	app := NewApp(nil)
	cancelled := false
	app.buckets.urlUpload = &urlUploadModel{
		phase:  urlUploadPhaseProgress,
		cancel: func() { cancelled = true },
	}

	model, cmd := app.Update(key("ctrl+c"))
	updated, ok := model.(App)
	if !ok {
		t.Fatalf("expected App model, got %T", model)
	}
	if !cancelled {
		t.Fatal("expected ctrl+c to trigger upload cancellation")
	}
	if cmd != nil {
		t.Fatalf("expected no quit command while URL upload is active, got %v", cmd)
	}
	if urlUploadPopup(updated.buckets) == nil {
		t.Fatal("expected URL upload modal to remain active until cancellation result arrives")
	}
}

func TestURLUploadRequiresResolvedReviewBeforeMutation(t *testing.T) {
	m := newURLUpload(nil, "bucket", "region", "folder/")
	m.urlInput.SetValue("https://example.com/file")
	m, _ = m.Update(key("enter"))
	if m.phase != urlUploadPhaseResolve {
		t.Fatal("upload started before destination review")
	}
	tag := "existing"
	m, _ = m.Update(urlUploadResolvedMsg{ID: m.id, resolved: httpcopy.Resolved{URL: "https://example.com/file", Key: "folder/report.txt", BytesTotal: 4}, condition: &tag})
	if m.phase != urlUploadPhaseReview {
		t.Fatal("missing destination review")
	}
	m, cmd := m.Update(key("enter"))
	if cmd != nil || m.phase != urlUploadPhaseReview {
		t.Fatal("Enter silently replaced existing object")
	}
	m, _ = m.Update(key("o"))
	m, _ = m.Update(key("enter"))
	if m.phase != urlUploadPhaseReview {
		t.Fatal("o replaced an existing object")
	}
	m.overwrite.input.SetValue("yes")
	m, _ = m.Update(key("enter"))
	if m.phase != urlUploadPhaseProgress {
		t.Fatal("explicit overwrite did not start upload")
	}
}
func TestURLUploadResolveFailureKeepsInputs(t *testing.T) {
	m := newURLUpload(nil, "bucket", "region", "")
	m.urlInput.SetValue("https://example.com/file")
	m, _ = m.Update(key("enter"))
	m, _ = m.Update(urlUploadResolveFailedMsg{ID: m.id, err: errors.New("access denied")})
	if m.phase != urlUploadPhaseInput || m.urlInput.Value() == "" || shownLine(m.inputErr) == "" {
		t.Fatal("failed check lost source or error")
	}
}
func TestURLUploadEscapeCancelsProgress(t *testing.T) {
	m := newURLUpload(nil, "bucket", "region", "")
	m.phase = urlUploadPhaseProgress
	cancelled := false
	m.cancel = func() { cancelled = true }
	m, _ = m.Update(key("esc"))
	if !cancelled || !m.cancelling {
		t.Fatal("Escape did not cancel while preserving progress")
	}
}

func TestURLUploadFailureKeepsRetryInputs(t *testing.T) {
	m := newURLUpload(nil, "bucket", "region", "")
	m.urlInput.SetValue("https://example.com/file")
	m.keyInput.SetValue("destination")
	m.phase = urlUploadPhaseProgress
	m = m.failed(errors.New("destination changed"))
	if m.phase != urlUploadPhaseInput || m.urlInput.Value() == "" || m.keyInput.Value() != "destination" || shownLine(m.inputErr) != "destination changed" {
		t.Fatal("upload failure lost editable retry state")
	}
}
func TestURLUploadIgnoresStaleResolve(t *testing.T) {
	m := newURLUpload(nil, "bucket", "region", "")
	m.phase = urlUploadPhaseResolve
	m, _ = m.Update(urlUploadResolvedMsg{ID: m.id + 1, resolved: httpcopy.Resolved{Key: "other"}})
	if m.phase != urlUploadPhaseResolve || m.resolved.Key != "" {
		t.Fatal("stale resolve changed upload")
	}
}

// The ETA uses the measured rate, not the rate as rounded for display.
func TestTransferETAUsesTheMeasuredRate(t *testing.T) {
	const mib = 1 << 20
	r := rateMeter{rate: 1.04 * mib} // shown as 1.0 MiB/s
	got := r.status(transferProgress{done: 0, total: 104 * mib})
	if !strings.Contains(got, "1.0 MiB/s") || !strings.HasSuffix(got, "ETA 1m40s") {
		t.Fatalf("status %q, want the rate shown rounded and ETA 1m40s", got)
	}
}

// The review shows the source only through httpresolve.RedactURL: no
// userinfo, no signed query. Review: #102 comment 4785344736.
func TestURLUploadReviewRedactsTheSourceURL(t *testing.T) {
	m := newURLUpload(nil, "example-bucket", "us-east-1", "folder/")
	m.urlInput.SetValue("https://example.com/file")
	m, _ = m.Update(key("enter"))
	signed := "https://alice:hunter2@downloads.example.com/files/report.txt?X-Amz-Signature=deadbeefcafe&X-Amz-Credential=EXAMPLEKEYID"
	m, _ = m.Update(urlUploadResolvedMsg{ID: m.id, resolved: httpcopy.Resolved{URL: signed, Key: "folder/report.txt", BytesTotal: 4}})
	if m.phase != urlUploadPhaseReview {
		t.Fatal("missing review")
	}
	view := ansi.Strip(m.View())
	flat := strings.Join(strings.Fields(strings.ReplaceAll(view, "│", " ")), "")
	for _, secret := range []string{"alice", "hunter2", "Signature", "deadbeefcafe", "EXAMPLEKEYID"} {
		if strings.Contains(flat, secret) {
			t.Fatalf("review shows %q:\n%s", secret, view)
		}
	}
	if !strings.Contains(flat, "https://downloads.example.com/files/report.txt?…") {
		t.Fatalf("review lacks the redacted source:\n%s", view)
	}
}

// RedactURL returns raw text, so the review must escape the source itself:
// an invisible character in the host shows as a visible escape.
func TestURLUploadReviewEscapesTheRedactedSource(t *testing.T) {
	m := newURLUpload(nil, "example-bucket", "us-east-1", "folder/")
	m.urlInput.SetValue("https://example.com/file")
	m, _ = m.Update(key("enter"))
	hostile := "https://down\u200bloads.example.com/files/report.txt"
	m, _ = m.Update(urlUploadResolvedMsg{ID: m.id, resolved: httpcopy.Resolved{URL: hostile, Key: "folder/report.txt", BytesTotal: 4}})
	if m.phase != urlUploadPhaseReview {
		t.Fatal("missing review")
	}
	view := m.View()
	if strings.ContainsRune(view, '\u200b') {
		t.Fatalf("review passes an invisible character through: %q", view)
	}
	if !strings.Contains(ansi.Strip(view), `\u200b`) {
		t.Fatalf("review does not show the escape visibly: %q", ansi.Strip(view))
	}
}

// A transfer that stops moving shows "stalled" instead of its last speed
// and ETA, and the speed comes back when bytes move again.
// Review: 4785346048.
func TestRateMeterShowsAStall(t *testing.T) {
	const mib = 1 << 20
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := transferProgress{done: mib, total: 10 * mib}
	r := newRateMeter(t0)
	r.observe(mib, t0.Add(time.Second))
	r.observe(mib, t0.Add(2*time.Second)) // one quiet tick: not yet
	if got := r.pace(p); !strings.Contains(got, "ETA") {
		t.Fatalf("pace after one quiet second = %q", got)
	}
	r.observe(mib, t0.Add(time.Second+stallAfter))
	if got := r.pace(p); got != "stalled" {
		t.Fatalf("pace after %v without bytes = %q, want stalled", stallAfter, got)
	}
	r.observe(2*mib, t0.Add(2*time.Second+stallAfter))
	p.done = 2 * mib
	if got := r.pace(p); got != "1.0 MiB/s - ETA 8s" {
		t.Fatalf("pace after bytes moved again = %q", got)
	}
}

// Upload progress counts bytes read, and the uploader reads a whole part
// before sending it. A 40 MiB upload on a 5 MiB/s link reads 40/40 at the
// first tick, then sends for about 8 s with no progress: never "stalled",
// and no frozen speed or ETA, but "sending…". Bytes read again bring the
// speed back. Review: round 3, item 1.
func TestUploadMeterNeverShowsStalled(t *testing.T) {
	const mib = 1 << 20
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := transferProgress{done: 40 * mib, total: 40 * mib}
	r := newUploadMeter(t0)
	r.observe(40*mib, t0.Add(250*time.Millisecond))
	for _, at := range []time.Duration{500 * time.Millisecond, 2 * time.Second, 9 * time.Second} {
		r.observe(40*mib, t0.Add(at))
		if got := r.pace(p); got != "sending…" {
			t.Fatalf("pace %v into a 40 MiB upload = %q, want sending…", at, got)
		}
	}
	big := transferProgress{done: 64 * mib, total: 128 * mib}
	r = newUploadMeter(t0)
	r.observe(64*mib, t0.Add(time.Second))
	r.observe(64*mib, t0.Add(10*time.Second))
	if got := r.pace(big); got != "sending…" {
		t.Fatalf("pace while the first part sends = %q", got)
	}
	r.observe(65*mib, t0.Add(11*time.Second))
	big.done = 65 * mib
	if got := r.pace(big); !strings.Contains(got, "ETA") {
		t.Fatalf("pace once reading resumes = %q", got)
	}
}
