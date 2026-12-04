//go:build unix

package tui

import (
	"io/fs"
	"os"
	"syscall"
)

// openRegularFile opens path for reading only if it is a regular file, after
// following links. The open is non-blocking, so a FIFO or device swapped in
// after the picker listed a file can't hang the upload; the type check uses
// the open descriptor, so it and the read see the same file.
func openRegularFile(path string) (*os.File, os.FileInfo, error) {
	var fd int
	var err error
	for {
		fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return nil, nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var st syscall.Stat_t
	if err = syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return nil, nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if refusedFileMode(unixFileType(uint32(st.Mode))) {
		_ = syscall.Close(fd)
		return nil, nil, errNotRegular(path)
	}
	// Reads are blocking from here, as with os.Open.
	if err = syscall.SetNonblock(fd, false); err != nil {
		_ = syscall.Close(fd)
		return nil, nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// unixFileType is the FileMode type bits for a stat(2) mode, as os.Stat
// reports them.
func unixFileType(mode uint32) fs.FileMode {
	switch mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		return 0
	case syscall.S_IFDIR:
		return fs.ModeDir
	case syscall.S_IFIFO:
		return fs.ModeNamedPipe
	case syscall.S_IFSOCK:
		return fs.ModeSocket
	case syscall.S_IFCHR:
		return fs.ModeDevice | fs.ModeCharDevice
	case syscall.S_IFBLK:
		return fs.ModeDevice
	case syscall.S_IFLNK:
		return fs.ModeSymlink
	}
	return fs.ModeIrregular
}
