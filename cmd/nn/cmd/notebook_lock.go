//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package cmd

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"time"
)

// The directory inode is identical across config directories and symlink aliases.
// No stale PID file, lock-file unlink race, or extra notebook content.
func withNotebookLock(dir string, apply bool, run func() error) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	// Bounded waiting permits ordinary cross-process transactions to drain without
	// deadlocking on a writer invoked synchronously by a pre-commit hook.
	deadline := time.Now().Add(3 * time.Second)
	for {
		e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !apply && e == unix.EWOULDBLOCK && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if e != unix.EINTR {
			break
		}
	}
	if e != nil {
		return fmt.Errorf("cannot lock notebook (retry if busy): %w", e)
	}
	return run()
}
