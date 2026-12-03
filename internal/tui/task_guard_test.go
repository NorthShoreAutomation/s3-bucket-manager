package tui

import (
	"context"
	"errors"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// readFailure is a failed prefix listing for the open bucket, current for m.
func readFailure(m *bucketsModel) bucketErrorMsg {
	return bucketErrorMsg{err: errors.New("network"), kind: errPrefixes, bucket: "example-bucket", request: m.open.prefixLoad.next()}
}

func taskTestModel() bucketsModel {
	m := bucketsModel{client: &awsClient.Client{}}
	openTestBucket(&m, bucketItem{name: "example-bucket"})
	goToTab(&m, tabAccess)
	return m
}

// A failed read never ends or cancels the change, transfer or bulk delete
// running beside it.
func TestReadFailureLeavesRunningTasksAlone(t *testing.T) {
	t.Run("change", func(t *testing.T) {
		m := taskTestModel()
		ctx, _ := m.mutation.start()
		m, _ = m.update(readFailure(&m))
		if ctx.Err() != nil || !m.mutation.running {
			t.Fatalf("read failure ended the change: running=%v ctx=%v", m.mutation.running, ctx.Err())
		}
	})
	t.Run("bulk delete", func(t *testing.T) {
		m := taskTestModel()
		ctx, _ := m.bulkDelete.start()
		m.bulkDelete.progress = "Deleting selected items..."
		m, _ = m.update(readFailure(&m))
		if ctx.Err() != nil || !m.bulkDelete.running || m.bulkDelete.progress == "" {
			t.Fatalf("read failure ended the bulk delete: running=%v ctx=%v", m.bulkDelete.running, ctx.Err())
		}
	})
	t.Run("transfer", func(t *testing.T) {
		m := taskTestModel()
		ctx, _ := m.transfer.start()
		m.transfer.snap = newProgressFeed(transferProgress{total: -1})
		m, _ = m.update(readFailure(&m))
		if ctx.Err() != nil || !m.transfer.running || m.transfer.snap == nil {
			t.Fatalf("read failure ended the transfer: running=%v ctx=%v", m.transfer.running, ctx.Err())
		}
	})
}

// Starting a task cancels the one it replaces.
func TestTaskStartCancelsTheTaskItReplaces(t *testing.T) {
	var tk task
	first, _ := tk.start()
	second, _ := tk.start()
	if !errors.Is(first.Err(), context.Canceled) || second.Err() != nil {
		t.Fatalf("first=%v second=%v", first.Err(), second.Err())
	}
}

// A result from an older change does not end the one running now.
func TestStaleChangeResultIsIgnored(t *testing.T) {
	m := taskTestModel()
	_, old := m.mutation.start()
	ctx, _ := m.mutation.start()
	for _, msg := range []any{
		operationDoneMsg{message: "old", task: old},
		bucketErrorMsg{err: errors.New("old"), kind: errAccess, bucket: "example-bucket", task: old},
		bucketAccessUpdatedMsg{bucket: "example-bucket", message: "old", task: old},
		browseFolderCreatedMsg{prefix: "old/", message: "old", task: old},
	} {
		m, _ = m.update(msg)
		if !m.mutation.running || ctx.Err() != nil || m.detailMessage == "old" {
			t.Fatalf("%T from an older change ended the current one", msg)
		}
	}
}

// A tick left over from an earlier upload in the same dialog does not
// start a second tick chain beside the current upload's.
func TestLeftoverURLUploadTickStartsNoSecondChain(t *testing.T) {
	m := newURLUpload(nil, "example-bucket", "us-west-2", "")
	m.resolved.Key = "clients/acme/a.bin"
	m, _ = m.startUpload()
	old := m.tick
	m = m.failed(errors.New("network"))
	m, _ = m.startUpload()
	if _, cmd := m.Update(transferTickMsg{id: old}); cmd != nil {
		t.Fatal("leftover tick re-armed")
	}
	if _, cmd := m.Update(transferTickMsg{id: m.tick}); cmd == nil {
		t.Fatal("current tick did not re-arm")
	}
}
