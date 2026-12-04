package tui

import (
	"fmt"
	"io/fs"
	"os"
)

// refusedFileMode reports a folder, named pipe, socket or device: a local path
// that can't be uploaded as a file, and that may block when opened. Other
// modes are accepted, including ModeIrregular, which Windows reports for
// ordinary files with some reparse tags (compact /exe, cloud placeholders).
func refusedFileMode(mode fs.FileMode) bool {
	return mode.Type()&(fs.ModeDir|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice) != 0
}

// errNotRegular reports a local upload source that is not a regular file.
func errNotRegular(path string) error {
	return &os.PathError{Op: "open", Path: path, Err: fmt.Errorf("not a regular file")}
}
