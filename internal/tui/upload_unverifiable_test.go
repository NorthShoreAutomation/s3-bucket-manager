package tui

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/httpcopy"
)

// writeOnlyS3 models a drop-box key: HeadObject is denied (403 Forbidden, as
// S3 returns for a body-less HEAD) while PutObject is allowed.
type writeOnlyS3 struct {
	awsClient.S3API
	etag   *string // when set, HeadObject succeeds with this ETag
	putErr error

	mu  sync.Mutex
	put *s3.PutObjectInput
}

func (s *writeOnlyS3) HeadObject(_ context.Context, _ *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	if s.etag != nil {
		return &s3.HeadObjectOutput{ETag: s.etag}, nil
	}
	return nil, &smithy.OperationError{ServiceID: "S3", OperationName: "HeadObject", Err: &smithy.GenericAPIError{Code: "Forbidden", Message: "Forbidden"}}
}

func (s *writeOnlyS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	_, _ = io.Copy(io.Discard, in.Body)
	s.mu.Lock()
	s.put = in
	s.mu.Unlock()
	if s.putErr != nil {
		return nil, s.putErr
	}
	return &s3.PutObjectOutput{}, nil
}

func (s *writeOnlyS3) lastPut() *s3.PutObjectInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.put
}

var errPreconditionFailed = &smithy.OperationError{ServiceID: "S3", OperationName: "PutObject", Err: &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "At least one of the pre-conditions you specified did not hold"}}

// runUntil executes cmd, expanding batches, and returns the first message
// accepted by want. Unwanted messages (ticks) are discarded.
func runUntil(t *testing.T, cmd tea.Cmd, want func(tea.Msg) bool) tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if found := runUntil(t, c, want); found != nil {
				return found
			}
		}
		return nil
	}
	if want(msg) {
		return msg
	}
	return nil
}

func uploadReviewModel(t *testing.T, stub *writeOnlyS3) bucketsModel {
	t.Helper()
	source := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(source, []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newBucketsModel(&awsClient.Client{S3: stub})
	m.items = []bucketItem{{name: "bucket"}}
	m.mode = bucketDetail
	m, cmd := m.prepareLocalUpload(source)
	checked, ok := cmd().(transferCheckedMsg)
	if !ok {
		t.Fatal("upload review did not check the destination")
	}
	m, _ = m.updateTransferChecked(checked)
	return m
}

func runTransfer(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msg := runUntil(t, cmd, func(msg tea.Msg) bool {
		switch msg.(type) {
		case uploadDoneMsg, bucketErrorMsg:
			return true
		}
		return false
	})
	if msg == nil {
		t.Fatal("transfer produced no result")
	}
	return msg
}

func TestUploadReviewUnverifiableDestinationUploadsWithoutOverwrite(t *testing.T) {
	stub := &writeOnlyS3{}
	m := uploadReviewModel(t, stub)
	r := m.transferReview
	if r.err != nil || !r.checked || r.exists || r.condition != nil {
		t.Fatalf("denied check was not treated as unverifiable: checked=%v exists=%v err=%v", r.checked, r.exists, r.err)
	}
	view := strings.Join(strings.Fields(strings.ReplaceAll(m.viewTransferReview(), "│", "")), " ")
	for _, want := range []string{"Can't check whether the destination exists", "s3:GetObject", "fail rather than overwrite", "Enter upload anyway"} {
		if !strings.Contains(view, want) {
			t.Fatalf("review missing %q:\n%s", want, view)
		}
	}
	m, cmd := m.updateTransferReview(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || m.transferSnap == nil {
		t.Fatal("Enter did not start the upload")
	}
	if _, ok := runTransfer(t, cmd).(uploadDoneMsg); !ok {
		t.Fatal("upload did not complete")
	}
	put := stub.lastPut()
	if put == nil || awssdk.ToString(put.IfNoneMatch) != "*" || put.IfMatch != nil {
		t.Fatalf("upload was not protected by If-None-Match: %+v", put)
	}
}

func TestUploadReviewUnverifiableDestinationExistsFailsWithoutOverwrite(t *testing.T) {
	stub := &writeOnlyS3{putErr: errPreconditionFailed}
	m := uploadReviewModel(t, stub)
	m, cmd := m.updateTransferReview(tea.KeyMsg{Type: tea.KeyEnter})
	msg := runTransfer(t, cmd)
	m, _ = m.update(msg)
	if m.transferReview == nil || m.transferReview.err == nil {
		t.Fatal("refused upload did not return to the review")
	}
	view := strings.Join(strings.Fields(strings.ReplaceAll(m.viewTransferReview(), "│", "")), " ")
	if !strings.Contains(view, "already exists") || !strings.Contains(view, "Nothing was overwritten") {
		t.Fatalf("refusal not explained:\n%s", view)
	}
	for _, key := range []tea.KeyMsg{{Type: tea.KeyEnter}, {Type: tea.KeyRunes, Runes: []rune("o")}} {
		if _, cmd := m.updateTransferReview(key); cmd != nil {
			t.Fatalf("%s retried after the destination was found to exist", key)
		}
	}
}

func TestUploadReviewExistingDestinationStillNeedsOverwriteConsent(t *testing.T) {
	stub := &writeOnlyS3{etag: ptr(`"old"`)}
	m := uploadReviewModel(t, stub)
	if !m.transferReview.exists {
		t.Fatal("existing destination not detected")
	}
	m, cmd := m.updateTransferReview(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.transferSnap != nil {
		t.Fatal("Enter replaced an existing object without consent")
	}
	// Overwriting needs "yes" (it used to be the o key).
	for _, k := range []string{"o", "y"} {
		m, _ = m.updateTransferReview(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	m, cmd = m.updateTransferReview(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.transferSnap != nil {
		t.Fatal("o or y replaced an existing object")
	}
	m.transferReview.overwrite.input.SetValue("Yes")
	m, cmd = m.updateTransferReview(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("explicit overwrite did not start")
	}
	runTransfer(t, cmd)
	put := stub.lastPut()
	if put == nil || awssdk.ToString(put.IfMatch) != `"old"` || put.IfNoneMatch != nil {
		t.Fatalf("overwrite not bound to the reviewed object: %+v", put)
	}
}

func urlUploadToReview(t *testing.T, stub *writeOnlyS3) urlUploadModel {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("body"))
	}))
	t.Cleanup(server.Close)
	m := newURLUpload(&awsClient.Client{S3: stub}, "bucket", "", "")
	// The test server is on loopback, which the real client refuses.
	m.httpClient = server.Client()
	m.urlInput.SetValue(server.URL + "/file")
	m.keyInput.SetValue("dest.txt")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	msg := runUntil(t, cmd, func(msg tea.Msg) bool {
		switch msg.(type) {
		case urlUploadResolvedMsg, urlUploadResolveFailedMsg:
			return true
		}
		return false
	})
	m, _ = m.Update(msg)
	return m
}

func runURLUpload(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msg := runUntil(t, cmd, func(msg tea.Msg) bool {
		switch msg.(type) {
		case urlUploadDoneMsg, urlUploadErrMsg:
			return true
		}
		return false
	})
	if msg == nil {
		t.Fatal("URL upload produced no result")
	}
	return msg
}

func TestURLUploadUnverifiableDestinationUploadsWithoutOverwrite(t *testing.T) {
	stub := &writeOnlyS3{}
	m := urlUploadToReview(t, stub)
	if m.phase != urlUploadPhaseReview || m.condition != nil {
		t.Fatalf("denied check did not reach review: phase=%d error=%q", m.phase, m.inputError)
	}
	view := strings.Join(strings.Fields(strings.ReplaceAll(m.View(), "│", "")), " ")
	for _, want := range []string{"Can't check whether the destination exists", "s3:GetObject", "fail rather than overwrite", "Enter upload anyway"} {
		if !strings.Contains(view, want) {
			t.Fatalf("review missing %q:\n%s", want, view)
		}
	}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.phase != urlUploadPhaseProgress {
		t.Fatal("Enter did not start the upload")
	}
	if _, ok := runURLUpload(t, cmd).(urlUploadDoneMsg); !ok {
		t.Fatal("upload did not complete")
	}
	put := stub.lastPut()
	if put == nil || awssdk.ToString(put.IfNoneMatch) != "*" || put.IfMatch != nil {
		t.Fatalf("upload was not protected by If-None-Match: %+v", put)
	}
}

func TestURLUploadUnverifiableDestinationExistsFailsWithoutOverwrite(t *testing.T) {
	stub := &writeOnlyS3{putErr: errPreconditionFailed}
	m := urlUploadToReview(t, stub)
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	failure, ok := runURLUpload(t, cmd).(urlUploadErrMsg)
	if !ok {
		t.Fatal("refused upload reported success")
	}
	m = m.failed(failure.Err)
	if m.phase != urlUploadPhaseInput || !strings.Contains(m.inputError, "already exists") || !strings.Contains(m.inputError, "Nothing was overwritten") {
		t.Fatalf("refusal not explained: phase=%d error=%q", m.phase, m.inputError)
	}
}

// The TUI has no --allow-private-network: a URL on a loopback, private or
// link-local address is always refused.
func TestURLUploadRefusesPrivateAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("body"))
	}))
	t.Cleanup(server.Close)
	stub := &writeOnlyS3{}
	m := newURLUpload(&awsClient.Client{S3: stub}, "bucket", "", "")
	m.urlInput.SetValue(server.URL + "/file")
	m.keyInput.SetValue("dest.txt")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	msg := runUntil(t, cmd, func(msg tea.Msg) bool {
		switch msg.(type) {
		case urlUploadResolvedMsg, urlUploadResolveFailedMsg:
			return true
		}
		return false
	})
	failed, ok := msg.(urlUploadResolveFailedMsg)
	if !ok || !errors.Is(failed.err, httpcopy.ErrPrivateNetwork) {
		t.Fatalf("loopback source was not refused: %#v", msg)
	}
	m, _ = m.Update(msg)
	if !strings.Contains(m.inputError, "private, loopback or link-local") || strings.Contains(m.inputError, "--allow") {
		t.Fatalf("message: %q", m.inputError)
	}
}

// A failed URL upload names neither the link's query nor its user info,
// in the status line or the details view.
func TestURLUploadErrorRedactsURL(t *testing.T) {
	for _, raw := range []string{"https://user:pass@example.com/f?X-Amz-Signature=SECRET", "https://wetransfer.com/downloads/HASHSECRET", "https://exa mple.com/?X-Amz-Signature=SECRET"} {
		m := newURLUpload(&awsClient.Client{S3: &writeOnlyS3{}}, "bucket", "", "")
		m.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("network unavailable")
		})}
		m.urlInput.SetValue(raw)
		m.keyInput.SetValue("dest.txt")
		m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		msg := runUntil(t, cmd, func(msg tea.Msg) bool {
			_, failed := msg.(urlUploadResolveFailedMsg)
			return failed
		})
		m, _ = m.Update(msg)
		// The URL field itself keeps what the user pasted, so it can be edited.
		for _, text := range []string{m.inputError, errorDetails(m.inputErr)} {
			if strings.Contains(text, "SECRET") || strings.Contains(text, "pass") {
				t.Fatalf("%s: URL secret shown: %q", raw, text)
			}
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
