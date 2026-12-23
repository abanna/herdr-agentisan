package daemon

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// LogCap is daemon.log's size cap: 10 MB, with one rotated file beside it.
const LogCap = 10 << 20

// LogWriter appends to daemon.log and keeps it under its cap. The write that
// would cross the cap first moves the file to daemon.log.1, replacing any
// older one, so at most two files exist. Logs live in a plain file rather
// than the state database, so the log survives whatever broke the database.
type LogWriter struct {
	mu   sync.Mutex
	path string
	cap  int64
	f    *os.File
	size int64

	reopen bool // f no longer names the active log
}

// NewLogWriter opens path for appending, owner-only.
func NewLogWriter(path string, capBytes int64) (*LogWriter, error) {
	w := &LogWriter{path: path, cap: capBytes}
	if err := w.open(0); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *LogWriter) open(writeSize int64) error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("%w: open %s: %w", ErrLog, w.path, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("%w: stat %s: %w", ErrLog, w.path, err)
	}
	// A replacement may have appeared since the move. Keep both files
	// intact if the pending write no longer fits.
	if w.reopen && st.Size() > 0 && writeSize > w.cap-st.Size() {
		_ = f.Close()
		return fmt.Errorf("%w: replacement log %s lacks room for %d bytes", ErrLog, w.path, writeSize)
	}
	w.f, w.size = f, st.Size()
	return nil
}

// Write appends p, rotating first when p would take the file past its cap. A
// single write larger than the cap still lands whole, in a fresh file.
func (w *LogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reopen || (w.size > 0 && w.size+int64(len(p)) > w.cap) {
		if err := w.rotate(int64(len(p))); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("%w: write %s: %w", ErrLog, w.path, err)
	}
	return n, nil
}

// Keep the old descriptor until the new log opens. Once the active path
// moves or disappears, even a small write must retry just the open.
func (w *LogWriter) rotate(writeSize int64) error {
	if !w.reopen {
		if err := os.Rename(w.path, w.path+".1"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: rotate %s: %w", ErrLog, w.path, err)
		}
		w.reopen = true
	}
	old := w.f
	if err := w.open(writeSize); err != nil {
		return err
	}
	w.reopen = false
	_ = old.Close()
	return nil
}

// Close closes the log file.
func (w *LogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.f.Close(); err != nil {
		return fmt.Errorf("%w: close %s: %w", ErrLog, w.path, err)
	}
	return nil
}
