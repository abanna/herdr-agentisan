package skillinstall

import "testing"

// SetRename makes publish's renames call f until the test ends.
func SetRename(t testing.TB, f func(oldpath, newpath string) error) {
	old := rename
	rename = f
	t.Cleanup(func() { rename = old })
}

// Rename is publish's rename now, for a test that wraps it.
func Rename() func(oldpath, newpath string) error { return rename }
