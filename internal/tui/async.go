package tui

import (
	"context"
	"sync/atomic"
)

// requestIDs numbers every request and task of the process. An id is never
// 0, so a message without one is never current.
var requestIDs atomic.Uint64

// newRequestID returns a fresh request id.
func newRequestID() uint64 { return requestIDs.Add(1) }

// latest guards one kind of read: only the result of the newest request
// counts, so a slow older result never replaces a newer one.
type latest uint64

// next starts a request, making every earlier one stale, and returns its id.
func (l *latest) next() uint64 {
	id := newRequestID()
	*l = latest(id)
	return id
}

// current reports whether id is the newest request's.
func (l latest) current(id uint64) bool { return id != 0 && uint64(l) == id }

// task is one cancellable change on its way. The zero task is idle.
type task struct {
	id         uint64
	running    bool
	cancelling bool
	cancel     context.CancelFunc
}

// start begins the task and returns its context and id. A task still
// running is cancelled first, so its result is never current.
func (t *task) start() (context.Context, uint64) {
	if t.cancel != nil {
		t.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	*t = task{id: newRequestID(), running: true, cancel: cancel}
	return ctx, t.id
}

// requestCancel cancels the task's context. The task keeps running until
// its result arrives, since the service may still complete the change.
func (t *task) requestCancel() {
	if !t.running {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	t.cancelling = true
}

// stop cancels the task's context without marking it cancelling, for
// work whose status already says what stopping leaves behind.
func (t *task) stop() {
	if t.running && t.cancel != nil {
		t.cancel()
	}
}

// finish ends the task and releases its context.
func (t *task) finish() {
	if t.cancel != nil {
		t.cancel()
	}
	*t = task{}
}

// current reports whether id is the running task's.
func (t task) current(id uint64) bool { return id != 0 && t.id == id }
