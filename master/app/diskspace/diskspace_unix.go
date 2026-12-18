//go:build !windows

package diskspace

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Available returns the number of bytes available to the current user on the
// filesystem containing path.
func Available(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("statfs %q: %w", path, err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
