//go:build !linux

package report

import "golang.org/x/sys/unix"

// The lock belongs to the process. Every hook and step is its own.
const getLock, setLock = unix.F_GETLK, unix.F_SETLK
