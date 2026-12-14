package report

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// systemReaders reads the process table from /proc.
func systemReaders() (StatFunc, CmdlineFunc) {
	proc := os.DirFS("/proc")
	return ProcStat(proc), ProcCmdline(proc)
}

// systemStartedAt puts /proc's starts on the wall clock through /proc/stat's
// boot time.
func systemStartedAt() StartedAtFunc {
	return ProcStartedAt(os.DirFS("/proc"))
}

// systemHasChildren reads /proc/<pid>/task/<pid>/children (a shell's main
// thread's); a kernel without CONFIG_PROC_CHILDREN has none: an error.
// A stdin that is not a terminal (/dev/pts/*) is busy too: a script fed in.
func systemHasChildren(pid int) (bool, error) {
	raw, err := fs.ReadFile(os.DirFS("/proc"), fmt.Sprintf("%d/task/%d/children", pid, pid))
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrProcStat, err)
	}
	in, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/0", pid))
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrProcStat, err)
	}
	return len(raw) > 0 || !strings.HasPrefix(in, "/dev/pts/"), nil
}
