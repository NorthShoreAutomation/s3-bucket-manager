package tui

import (
	"context"
	"errors"
	"testing"
)

// Starting a task cancels the one it replaces.
func TestTaskStartCancelsTheTaskItReplaces(t *testing.T) {
	var tk task
	first, _ := tk.start()
	second, _ := tk.start()
	if !errors.Is(first.Err(), context.Canceled) || second.Err() != nil {
		t.Fatalf("first=%v second=%v", first.Err(), second.Err())
	}
}
