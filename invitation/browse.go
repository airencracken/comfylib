// SPDX-License-Identifier: AGPL-3.0-or-later

package invitation

import (
	"errors"
	"math"
	"net/url"
	"strconv"
)

// PageSize is the number of invitations shown. Read one extra row for Older.
const PageSize = 100

// Browse selects invitations in descending ID order. Start is inclusive.
// OnlyOpen excludes expired, revoked and exhausted invitations.
type Browse struct {
	Start    int64
	OnlyOpen bool
}

// ParseBrowse rejects ambiguous filters. Links carry a row number, never a code.
func ParseBrowse(rawQuery string) (Browse, error) {
	q, err := url.ParseQuery(rawQuery)
	invalid := errors.New("invalid invitation page")
	if err != nil || len(q["start"]) > 1 || len(q["open"]) > 1 || (q.Has("open") && q.Get("open") != "1") {
		return Browse{}, invalid
	}
	b := Browse{OnlyOpen: q.Has("open")}
	if q.Has("start") {
		id, err := strconv.ParseInt(q.Get("start"), 10, 64)
		if err != nil || id < 1 || strconv.FormatInt(id, 10) != q.Get("start") {
			return Browse{}, invalid
		}
		b.Start = id
	}
	return b, nil
}

// UpperID is the inclusive upper bound for a positive database ID.
func (b Browse) UpperID() int64 {
	if b.Start == 0 {
		return math.MaxInt64
	}
	return b.Start
}

// Older returns the query for the first unseen invitation, keeping the filter.
func (b Browse) Older(id int64) string {
	if id <= 0 || id >= b.UpperID() {
		return ""
	}
	q := url.Values{"start": {strconv.FormatInt(id, 10)}}
	if b.OnlyOpen {
		q.Set("open", "1")
	}
	return "?" + q.Encode()
}
