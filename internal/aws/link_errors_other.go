//go:build !windows

package aws

import "syscall"

// Errors from link(2) on file systems or mounts without hard links.
var linkUnsupportedErrnos = []error{
	syscall.EPERM, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.EXDEV, syscall.ENOSYS,
}
