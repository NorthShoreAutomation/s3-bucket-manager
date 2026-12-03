package httpcopy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

// stallingBody sends first, then sends nothing until the request is
// cancelled, as a stalled server does.
type stallingBody struct {
	ctx   context.Context
	first []byte
}

func (b *stallingBody) Read(p []byte) (int, error) {
	if len(b.first) > 0 {
		n := copy(p, b.first)
		b.first = b.first[n:]
		return n, nil
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *stallingBody) Close() error { return nil }

func stallingClient() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: -1,
			Body: &stallingBody{ctx: r.Context(), first: []byte("partial")}}, nil
	})}
}

func TestStalledSourceIsAborted(t *testing.T) {
	up := &fakeUploader{}
	done := make(chan error, 1)
	go func() {
		_, err := Run(context.Background(), up, Options{URL: "https://example.com/f", Key: "k", HTTPClient: stallingClient(), idleTimeout: 50 * time.Millisecond})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSourceStalled) {
			t.Fatalf("err = %v, want ErrSourceStalled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stalled source was not aborted")
	}
}

// slowUploader stops reading for a while, as the SDK does while a part
// uploads. The source is not idle then: no read is waiting on it.
type slowUploader struct{}

func (f *slowUploader) UploadStream(_ context.Context, _, _, _ string, body io.Reader, _ int64, _ int) error {
	buf := make([]byte, 2)
	for {
		_, err := body.Read(buf)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		time.Sleep(60 * time.Millisecond)
	}
}

func TestSlowUploadIsNotAStall(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return makeResponse(200, "0123456789", nil), nil
	})}
	if _, err := Run(context.Background(), &slowUploader{}, Options{URL: "https://example.com/f", Key: "k", HTTPClient: client, idleTimeout: 20 * time.Millisecond}); err != nil {
		t.Fatalf("slow upload treated as a stall: %v", err)
	}
}
