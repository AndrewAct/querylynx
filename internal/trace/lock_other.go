//go:build !unix

package trace

import "os"

// Without flock, appends rely on O_APPEND alone.
func lock(*os.File) error   { return nil }
func unlock(*os.File) error { return nil }
