// SPDX-License-Identifier: AGPL-3.0-or-later

// Package smallnet reads and writes the files of small neural nets that ship
// inside an app: tables of numbers kept as one byte each, plain floats and
// whatever else the app puts between them. It knows nothing about any net.
// Each app keeps its own nets, their layers and what it does with the answers.
//
// Reading is safe on damaged and hostile files. Nothing is read past the end,
// no size from a file is trusted, and what cannot be right is an error rather
// than a panic.
package smallnet

import (
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
)

// ErrDamaged reports a file that is cut short, too long, altered or of
// another net.
var ErrDamaged = errors.New("the net file is damaged or belongs to another net")

// maxScale is above any scale a trained net has. A row's scale is what its
// whole numbers, from -127 to 127, are multiplied by.
const maxScale = 1e6

// scaleSize is the length of the float32 in front of each row.
const scaleSize = 4

// Bucket picks the row of a table, from 0 to rows-1, that stands for a clue,
// such as a word. Different clues can share a row. The same clue has the same
// row in every version and on every machine, since trained nets rely on it.
// It panics when rows is 0.
func Bucket(clue string, rows uint32) uint32 {
	return crc32.ChecksumIEEE([]byte(clue)) % rows
}

// Inflate unpacks a gzip file of at most limit bytes unpacked, and checks its
// checksum. A larger one is refused before more than limit bytes are kept.
func Inflate(r io.Reader, limit int) ([]byte, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	data, err := io.ReadAll(io.LimitReader(z, int64(max(limit, 0))+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%w: it is over %d bytes", ErrDamaged, limit)
	}
	return data, nil
}

// Reader hands out the parts of a file in the order they were written. After
// a failure every part is empty and Err and Finish return the first failure,
// so an app can read all parts and check once, before it uses any of them.
type Reader struct {
	data []byte
	err  error
}

// NewReader reads data, which must start with header. An app names its format
// and version there; "" is for formats without one. Parts can share memory
// with data, so data must not change afterward.
func NewReader(data []byte, header string) *Reader {
	r := &Reader{data: data}
	if string(r.Bytes(len(header))) != header {
		r.fail("it starts with something else")
	}
	return r
}

func (r *Reader) fail(why string) {
	if r.err == nil {
		r.err = fmt.Errorf("%w: %s", ErrDamaged, why)
	}
}

// Err is the first failure so far.
func (r *Reader) Err() error { return r.err }

// Finish returns the first failure, or an error when data is left over.
func (r *Reader) Finish() error {
	if len(r.data) != 0 {
		r.fail("it is too long")
	}
	return r.err
}

// Bytes returns the next n bytes without copying them.
func (r *Reader) Bytes(n int) []byte {
	if n < 0 || n > len(r.data) {
		r.fail("it is too short")
	}
	if r.err != nil {
		return nil
	}
	out := r.data[:n:n]
	r.data = r.data[n:]
	return out
}

// Uint32 returns the next four bytes as a number, or 0 after a failure. Check
// a count against a limit before making room for that many of anything.
func (r *Reader) Uint32() uint32 {
	raw := r.Bytes(4)
	if raw == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(raw)
}

// Floats returns the next n plain float32 values. Infinities and values that
// are not numbers are refused.
func (r *Reader) Floats(n int) []float32 {
	if n < 0 || n > len(r.data)/4 {
		r.fail("it is too short")
	}
	if r.err != nil {
		return nil
	}
	raw := r.Bytes(4 * n)
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
		if v := float64(out[i]); math.IsNaN(v) || math.IsInf(v, 0) {
			r.fail("a value is not a number")
			return nil
		}
	}
	return out
}

// Table returns the next table as it is stored, and checks every row's scale.
func (r *Reader) Table(rows, columns int) Table {
	if rows < 0 || columns < 1 || columns > len(r.data) || rows > len(r.data)/(scaleSize+columns) {
		r.fail("it is too short")
	}
	if r.err != nil {
		return Table{}
	}
	t := Table{r.Bytes(rows * (scaleSize + columns)), rows, columns}
	for i := range rows {
		if scale := t.scale(i); !(scale >= 0 && scale < maxScale) {
			r.fail("a row has a wrong scale")
			return Table{}
		}
	}
	return t
}

// Table is a table in its stored form: for each row a float32 scale, and then
// one byte a value. It takes a quarter of the memory of its values. Its zero
// value has no rows. Any number of goroutines can read it.
type Table struct {
	data          []byte
	rows, columns int
}

func (t Table) scale(row int) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(t.data[row*(scaleSize+t.columns):]))
}

// Row writes the values of a row to out, which holds at least one row. It
// panics, like a slice, when the table has no such row.
func (t Table) Row(row int, out []float32) {
	stored := t.data[row*(scaleSize+t.columns):][:scaleSize+t.columns]
	scale := math.Float32frombits(binary.LittleEndian.Uint32(stored))
	for i, v := range stored[scaleSize:] {
		out[i] = scale * float32(int8(v)) //nolint:gosec // The byte is a signed one, as AppendTable stores it.
	}
}

// Values returns every row, one after another.
func (t Table) Values() []float32 {
	out := make([]float32, t.rows*t.columns)
	for i := range t.rows {
		t.Row(i, out[i*t.columns:][:t.columns])
	}
	return out
}

// AppendTable adds rows of values to a file in the form Table reads. A value
// is off by at most half of a 127th of the largest one in its row. It is for
// the programs that make nets, and panics when the values do not divide into
// rows, or when a row has a value that Table would refuse.
func AppendTable(file []byte, values []float32, columns int) []byte {
	if columns < 1 || len(values)%columns != 0 {
		panic("smallnet: uneven table")
	}
	for ; len(values) > 0; values = values[columns:] {
		row := values[:columns]
		var most float32
		for _, v := range row {
			most = max(most, float32(math.Abs(float64(v))))
		}
		scale := most / math.MaxInt8
		if !(scale < maxScale) {
			panic("smallnet: a value is too large or not a number")
		}
		file = binary.LittleEndian.AppendUint32(file, math.Float32bits(scale))
		for _, v := range row {
			var small float64
			if scale > 0 {
				small = math.RoundToEven(float64(v / scale))
			}
			// The scale of a row of next to nothing is too coarse to divide by.
			file = append(file, byte(int8(max(-math.MaxInt8, min(math.MaxInt8, small))))) //nolint:gosec // Row reads the byte as a signed one.
		}
	}
	return file
}

// AppendFloats adds values to a file in the form Floats reads. It panics on
// infinities and values that are not numbers.
func AppendFloats(file []byte, values []float32) []byte {
	for _, v := range values {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			panic("smallnet: a value is not a number")
		}
		file = binary.LittleEndian.AppendUint32(file, math.Float32bits(v))
	}
	return file
}
