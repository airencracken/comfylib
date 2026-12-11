// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"cmp"
	"context"
	"slices"
)

// History lists links newest first, reserving space in a bounded management
// view for working links. A burst of short-lived links must not hide the
// revoke button for an older working link. Both reads use the same scope.
func (l *Links) History(ctx context.Context, actor Actor, filter Filter) ([]Link, error) {
	recent, err := l.List(ctx, actor, filter)
	if err != nil || filter.Limit <= 0 || len(recent) < filter.Limit || !filter.WorkingAt.IsZero() {
		return recent, err
	}
	filter.WorkingAt = l.cfg.Now()
	working, err := l.List(ctx, actor, filter)
	if err != nil {
		return nil, err
	}
	if len(working) == filter.Limit {
		return working, nil
	}
	for _, link := range recent {
		if !link.Active(filter.WorkingAt) {
			working = append(working, link)
			if len(working) == filter.Limit {
				break
			}
		}
	}
	slices.SortFunc(working, func(a, b Link) int {
		if c := b.Created.Compare(a.Created); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return working, nil
}
