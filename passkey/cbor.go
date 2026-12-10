// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

// The decoder reads only the CBOR that WebAuthn uses: integers, byte and text
// strings, arrays, maps keyed by integers or text, and the simple values
// false, true and null. Everything else, including tags, floats and
// indefinite lengths, is refused, as are duplicate map keys, which would make
// a COSE key mean two things.

const (
	maxCBORDepth = 8
	maxCBORItems = 512
)

var errCBOR = errors.New("passkey: malformed CBOR")

type cborDecoder struct {
	data  []byte
	pos   int
	items int
}

// decodeCBOR reads one item from the start of data and returns it with the
// bytes that follow it. Integers decode to int64, byte strings to []byte,
// text to string, arrays to []any and maps to map[any]any keyed by int64 or
// string.
func decodeCBOR(data []byte) (any, []byte, error) {
	d := &cborDecoder{data: data}
	v, err := d.item(0)
	if err != nil {
		return nil, nil, err
	}
	return v, data[d.pos:], nil
}

// decodeCBORExact reads one item that must fill data.
func decodeCBORExact(data []byte) (any, error) {
	v, rest, err := decodeCBOR(data)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errCBOR
	}
	return v, nil
}

func (d *cborDecoder) head() (major byte, arg uint64, err error) {
	if d.pos >= len(d.data) {
		return 0, 0, errCBOR
	}
	initial := d.data[d.pos]
	d.pos++
	major, info := initial>>5, initial&0x1f
	var size int
	switch {
	case info < 24:
		return major, uint64(info), nil
	case info == 24:
		size = 1
	case info == 25:
		size = 2
	case info == 26:
		size = 4
	case info == 27:
		size = 8
	default:
		return 0, 0, errCBOR
	}
	if len(d.data)-d.pos < size {
		return 0, 0, errCBOR
	}
	raw := d.data[d.pos : d.pos+size]
	d.pos += size
	switch size {
	case 1:
		arg = uint64(raw[0])
	case 2:
		arg = uint64(binary.BigEndian.Uint16(raw))
	case 4:
		arg = uint64(binary.BigEndian.Uint32(raw))
	default:
		arg = binary.BigEndian.Uint64(raw)
	}
	return major, arg, nil
}

func (d *cborDecoder) item(depth int) (any, error) {
	if depth > maxCBORDepth {
		return nil, errCBOR
	}
	d.items++
	if d.items > maxCBORItems {
		return nil, errCBOR
	}
	major, arg, err := d.head()
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		if arg > math.MaxInt64 {
			return nil, errCBOR
		}
		return int64(arg), nil
	case 1:
		if arg > math.MaxInt64 {
			return nil, errCBOR
		}
		return -1 - int64(arg), nil
	case 2, 3:
		size, ok := d.length(arg, 1)
		if !ok {
			return nil, errCBOR
		}
		raw := d.data[d.pos : d.pos+size]
		d.pos += size
		if major == 3 {
			return string(raw), nil
		}
		return bytes.Clone(raw), nil
	case 4:
		return d.array(arg, depth)
	case 5:
		return d.mapping(arg, depth)
	case 7:
		return simple(arg)
	default:
		return nil, errCBOR
	}
}

func simple(arg uint64) (any, error) {
	switch arg {
	case 20:
		return false, nil
	case 21:
		return true, nil
	case 22:
		return nil, nil
	default:
		return nil, errCBOR
	}
}

// length converts a CBOR length or count to an int once it is known to fit
// in the remaining input, where each unit takes at least unit bytes.
func (d *cborDecoder) length(arg uint64, unit int) (int, bool) {
	remaining := (len(d.data) - d.pos) / unit
	if arg > uint64(remaining) { // #nosec G115 -- remaining is a nonnegative slice length.
		return 0, false
	}
	return int(arg), true // #nosec G115 -- arg is at most remaining, which is an int.
}

func (d *cborDecoder) array(count uint64, depth int) (any, error) {
	// Every element takes at least one byte, so a count beyond the remaining
	// input is malformed and must not size an allocation.
	size, ok := d.length(count, 1)
	if !ok {
		return nil, errCBOR
	}
	out := make([]any, 0, size)
	for range count {
		v, err := d.item(depth + 1)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (d *cborDecoder) mapping(count uint64, depth int) (any, error) {
	size, ok := d.length(count, 2)
	if !ok {
		return nil, errCBOR
	}
	out := make(map[any]any, size)
	for range count {
		key, err := d.item(depth + 1)
		if err != nil {
			return nil, err
		}
		switch key.(type) {
		case int64, string:
		default:
			return nil, errCBOR
		}
		if _, seen := out[key]; seen {
			return nil, errCBOR
		}
		value, err := d.item(depth + 1)
		if err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, nil
}
