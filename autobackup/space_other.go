// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package autobackup

import "math"

// freeSpace is not read here, so a full disk shows up while copying.
func freeSpace(string) (int64, error) { return math.MaxInt64, nil }
