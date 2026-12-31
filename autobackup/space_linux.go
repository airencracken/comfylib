// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"math"
	"syscall"
)

// freeSpace is what this account can still write to the disk holding path.
func freeSpace(path string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, err
	}
	return byteCount(s.Bavail, s.Bsize), nil
}

func byteCount(blocks uint64, size int64) int64 {
	if size <= 0 {
		return 0
	}
	if blocks > uint64(math.MaxInt64/size) { //nolint:gosec // Both are positive.
		return math.MaxInt64
	}
	return int64(blocks) * size //nolint:gosec // Bounded above.
}
