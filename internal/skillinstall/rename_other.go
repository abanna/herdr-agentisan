//go:build !linux && !darwin

package skillinstall

import "errors"

// renameNoReplace fails closed: this system has no rename that never replaces.
func renameNoReplace(string, string) error {
	return errors.ErrUnsupported
}
