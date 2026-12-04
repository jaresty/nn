//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly

package cmd

import "errors"

func withNotebookLock(dir string, apply bool, run func() error) error {
	if apply {
		return errors.New("guarded review apply not supported on this platform")
	}
	return run()
}
