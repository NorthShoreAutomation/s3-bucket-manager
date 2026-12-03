package tui

import (
	"reflect"
	"testing"
)

// Every task result type carries the task id withTask gives it: a result
// without one could never end its task, and busy() would stay true. The
// closures return taskResult, so a new type that is not stamped does not
// compile; this checks each stamp sets the id. Review: 4785346035.
func TestEveryTaskResultIsStamped(t *testing.T) {
	for _, r := range []taskResult{
		bucketErrorMsg{}, operationDoneMsg{}, browseFolderCreatedMsg{}, bucketAccessUpdatedMsg{},
		uploadDoneMsg{}, downloadDoneMsg{}, bucketDeleteCompleteMsg{},
	} {
		msg := withTask(7, func() taskResult { return r })()
		if got := reflect.ValueOf(msg).FieldByName("task").Uint(); got != 7 {
			t.Errorf("%T: task = %d, want 7", r, got)
		}
	}
}
