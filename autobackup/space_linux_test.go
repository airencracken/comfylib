// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"math"
	"path/filepath"
	"testing"
)

func TestFreeSpace(t *testing.T) {
	if n, err := freeSpace(t.TempDir()); err != nil || n <= 0 {
		t.Fatal(n, err)
	}
	if _, err := freeSpace(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing directory has free space")
	}
	for _, c := range []struct {
		blocks     uint64
		size, want int64
	}{{0, 4096, 0}, {3, 4096, 12288}, {3, 0, 0}, {3, -1, 0}, {math.MaxUint64, 4096, math.MaxInt64}, {math.MaxInt64, 1, math.MaxInt64}, {math.MaxInt64/2 + 1, 2, math.MaxInt64}} {
		if got := byteCount(c.blocks, c.size); got != c.want {
			t.Errorf("%d blocks of %d: %d, want %d", c.blocks, c.size, got, c.want)
		}
	}
}
