package tui

import (
	"fmt"
	"os"
)

// errNotRegular reports a local upload source that is not a regular file.
func errNotRegular(path string) error {
	return &os.PathError{Op: "open", Path: path, Err: fmt.Errorf("not a regular file")}
}
