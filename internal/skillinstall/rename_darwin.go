package skillinstall

import "golang.org/x/sys/unix"

// renameNoReplace moves stage to dest, failing with EEXIST when anything is
// there and ENOTSUP where the filesystem lacks RENAME_EXCL.
func renameNoReplace(stage, dest string) error {
	return unix.RenamexNp(stage, dest, unix.RENAME_EXCL) //nolint:wrapcheck // Install wraps it
}
