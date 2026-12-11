// SPDX-License-Identifier: AGPL-3.0-or-later

package invitation_test

import (
	"math"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/invitation"
)

func TestBrowse(t *testing.T) {
	b, err := invitation.ParseBrowse("")
	if err != nil || b.UpperID() != math.MaxInt64 || b.OnlyOpen || b.Older(0) != "" {
		t.Fatal(b, err)
	}
	for _, q := range []string{"open=0", "open=1&open=1", "start=-1", "start=0", "start=01", "start=1&start=1", "start=9223372036854775808", "start=1%00", "start=%", "start=", "start=+1", "start=" + strings.Repeat("9", 1024)} {
		if _, err := invitation.ParseBrowse(q); err == nil {
			t.Errorf("accepted %q", q)
		}
	}
	if err := quick.Check(func(n uint32, active bool) bool {
		id := int64(n) + 1
		from := invitation.Browse{OnlyOpen: active}
		to, err := invitation.ParseBrowse(strings.TrimPrefix(from.Older(id), "?"))
		return err == nil && to.UpperID() == id && to.OnlyOpen == active && to.Older(id) == "" && to.Older(id+1) == ""
	}, nil); err != nil {
		t.Fatal(err)
	}
}
