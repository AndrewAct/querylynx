//go:build unix

package trace

import (
	"os"
	"syscall"
)

// lock takes an exclusive advisory lock, so appends from several querylynx
// processes never interleave within a line.
func lock(f *os.File) error   { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
func unlock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
