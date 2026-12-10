// SPDX-License-Identifier: AGPL-3.0-or-later

package passkeytest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
)

// Encode writes the CBOR subset WebAuthn uses, with map keys in CTAP2
// canonical order: int, int64, string, []byte, bool, nil, []any and
// map[any]any. Tests use it to build hostile attestation objects and keys.
func Encode(v any) []byte { return encode(v) }

func encode(v any) []byte {
	var b bytes.Buffer
	write(&b, v)
	return b.Bytes()
}

func head(b *bytes.Buffer, major byte, n uint64) {
	switch {
	case n < 24:
		b.WriteByte(major<<5 | byte(n))
	case n <= 0xff:
		b.WriteByte(major<<5 | 24)
		b.WriteByte(byte(n))
	case n <= 0xffff:
		b.WriteByte(major<<5 | 25)
		b.Write(binary.BigEndian.AppendUint16(nil, uint16(n)))
	case n <= 0xffffffff:
		b.WriteByte(major<<5 | 26)
		b.Write(binary.BigEndian.AppendUint32(nil, uint32(n)))
	default:
		b.WriteByte(major<<5 | 27)
		b.Write(binary.BigEndian.AppendUint64(nil, n))
	}
}

func write(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case int:
		writeInt(b, int64(x))
	case int64:
		writeInt(b, x)
	case string:
		head(b, 3, uint64(len(x)))
		b.WriteString(x)
	case []byte:
		head(b, 2, uint64(len(x)))
		b.Write(x)
	case bool:
		if x {
			b.WriteByte(0xf5)
		} else {
			b.WriteByte(0xf4)
		}
	case nil:
		b.WriteByte(0xf6)
	case []any:
		head(b, 4, uint64(len(x)))
		for _, item := range x {
			write(b, item)
		}
	case map[any]any:
		writeMap(b, x)
	default:
		panic(fmt.Sprintf("passkeytest: cannot encode %T", v))
	}
}

func writeInt(b *bytes.Buffer, n int64) {
	if n >= 0 {
		head(b, 0, uint64(n))
		return
	}
	head(b, 1, uint64(-1-n))
}

func writeMap(b *bytes.Buffer, m map[any]any) {
	type pair struct{ key, value []byte }
	pairs := make([]pair, 0, len(m))
	for k, v := range m {
		pairs = append(pairs, pair{encode(k), encode(v)})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if len(pairs[i].key) != len(pairs[j].key) {
			return len(pairs[i].key) < len(pairs[j].key)
		}
		return bytes.Compare(pairs[i].key, pairs[j].key) < 0
	})
	head(b, 5, uint64(len(m)))
	for _, p := range pairs {
		b.Write(p.key)
		b.Write(p.value)
	}
}
