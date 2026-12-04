//go:build !unix

package tui

import "os"

// openRegularFile opens path for reading only if it is a regular file, after
// following links. The type check uses the open handle, so it and the read see
// the same file.
func openRegularFile(path string) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if refusedFileMode(info.Mode()) {
		f.Close()
		return nil, nil, errNotRegular(path)
	}
	return f, info, nil
}
