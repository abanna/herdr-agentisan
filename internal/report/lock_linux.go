package report

import "golang.org/x/sys/unix"

// The lock belongs to the open file, so it orders reports in one process too.
const getLock, setLock = unix.F_OFD_GETLK, unix.F_OFD_SETLK
