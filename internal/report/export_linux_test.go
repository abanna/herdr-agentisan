package report

import "golang.org/x/sys/unix"

// SetQueueCalls replaces the system calls a report's place depends on, until
// restore. No other report may run meanwhile.
func SetQueueCalls(lock func(uintptr, int, *unix.Flock_t) error, clock func(int32, *unix.Timespec) error) (restore func()) {
	oldLock, oldClock := fcntlFlock, clockGettime
	fcntlFlock, clockGettime = lock, clock
	return func() { fcntlFlock, clockGettime = oldLock, oldClock }
}
