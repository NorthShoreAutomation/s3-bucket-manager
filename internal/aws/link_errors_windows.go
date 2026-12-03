//go:build windows

package aws

import "syscall"

// Windows errors from CreateHardLink on volumes or shares without hard links:
// ERROR_INVALID_FUNCTION (FAT32/exFAT) and ERROR_NOT_SAME_DEVICE. Not-supported
// and access-denied codes are matched through errors.ErrUnsupported and
// os.ErrPermission.
var linkUnsupportedErrnos = []error{
	syscall.Errno(1),  // ERROR_INVALID_FUNCTION
	syscall.Errno(17), // ERROR_NOT_SAME_DEVICE
	syscall.EXDEV, syscall.EPERM, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS,
}
