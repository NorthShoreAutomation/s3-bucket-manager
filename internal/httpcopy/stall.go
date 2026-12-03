package httpcopy

import (
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// ErrSourceStalled is returned when the source sends no data for the idle
// timeout while s3m is waiting for it.
var ErrSourceStalled = errors.New("the source stopped sending data")

// defaultIdleTimeout is how long a read from the source may wait for data.
const defaultIdleTimeout = 60 * time.Second

// idleReader aborts the source when a single read waits longer than idle.
// Only time spent inside Read counts, so an upload that pauses reading
// while it sends a part to S3 is not mistaken for a stalled source.
type idleReader struct {
	r       io.Reader
	idle    time.Duration
	abort   func() // cancels the source request, unblocking the read
	stalled atomic.Bool
}

func (ir *idleReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(ir.idle, func() {
		ir.stalled.Store(true)
		ir.abort()
	})
	n, err := ir.r.Read(p)
	timer.Stop()
	if ir.stalled.Load() {
		return n, fmt.Errorf("%w for %s; the copy was stopped", ErrSourceStalled, ir.idle.Round(time.Second))
	}
	return n, err
}

// endReader calls onEnd once, when the source reports io.EOF: everything
// read after that is already buffered, so a pause is parts being sent.
type endReader struct {
	r     io.Reader
	onEnd func()
	ended bool
}

func (er *endReader) Read(p []byte) (int, error) {
	n, err := er.r.Read(p)
	if errors.Is(err, io.EOF) && !er.ended {
		er.ended = true
		er.onEnd()
	}
	return n, err
}
