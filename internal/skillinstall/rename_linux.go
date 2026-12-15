package skillinstall

import "golang.org/x/sys/unix"

// renameNoReplace moves stage to dest, failing with EEXIST when anything is
// there and EINVAL where the filesystem lacks RENAME_NOREPLACE.
func renameNoReplace(stage, dest string) error {
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) //nolint:wrapcheck // Install wraps it
}
