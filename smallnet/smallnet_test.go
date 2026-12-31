// SPDX-License-Identifier: AGPL-3.0-or-later

package smallnet

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/quick"
)

var (
	nan      = float32(math.NaN())
	infinity = float32(math.Inf(1))
)

// panics returns what f panicked with, or nil.
func panics(f func()) (what any) {
	defer func() { what = recover() }()
	f()
	return nil
}

// Shipped nets were written like this. Other bytes here would mean that they
// no longer load as they were made.
func TestTheStoredFormNeverChanges(t *testing.T) {
	t.Parallel()
	file := AppendTable([]byte("test net 1\n"), []float32{127, -254, 1, 0, 0, 0}, 3)
	file = AppendFloats(file, []float32{1, -2.5})
	file = binary.LittleEndian.AppendUint32(file, 7)
	want := "test net 1\n" + "\x00\x00\x00\x40\x40\x81\x00" + "\x00\x00\x00\x00\x00\x00\x00" + "\x00\x00\x80\x3f\x00\x00\x20\xc0" + "\x07\x00\x00\x00"
	if string(file) != want {
		t.Fatalf("wrote %q", file)
	}
	r := NewReader(file, "test net 1\n")
	table, plain, count := r.Table(2, 3), r.Floats(2), r.Uint32()
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if got := table.Values(); !slices.Equal(got, []float32{128, -254, 0, 0, 0, 0}) {
		t.Errorf("table %v", got)
	}
	row := []float32{9, 9, 9, 9}
	if table.Row(0, row); !slices.Equal(row, []float32{128, -254, 0, 9}) {
		t.Errorf("row %v", row)
	}
	if !slices.Equal(plain, []float32{1, -2.5}) || count != 7 {
		t.Errorf("plain %v, count %d", plain, count)
	}
	for clue, want := range map[string]uint32{"": 0, "a": 0xbe43, "tokyo": 0xccf0, "électricité": 0x8c70} {
		if got := Bucket(clue, 1<<16); got != want {
			t.Errorf("%q has row %#x, not %#x", clue, got, want)
		}
	}
}

func TestDamagedFilesAreRefused(t *testing.T) {
	t.Parallel()
	good := AppendFloats(AppendTable([]byte("net 1\n"), []float32{1, 2, 3, 4}, 2), []float32{5})
	scale := func(v float32) []byte {
		bad := slices.Clone(good)
		binary.LittleEndian.PutUint32(bad[6+6:], math.Float32bits(v)) // the second row
		return bad
	}
	plain := func(v float32) []byte {
		return binary.LittleEndian.AppendUint32(slices.Clone(good[:len(good)-4]), math.Float32bits(v))
	}
	read := func(data []byte) error {
		r := NewReader(data, "net 1\n")
		r.Table(2, 2)
		r.Floats(1)
		return r.Finish()
	}
	if err := read(good); err != nil {
		t.Fatal(err)
	}
	if err := read(scale(maxScale / 2)); err != nil {
		t.Errorf("a large scale: %v", err)
	}
	for name, bad := range map[string][]byte{
		"nothing": nil, "part of the header": good[:3], "another version": append([]byte("net 2\n"), good[6:]...), "one byte more": append(slices.Clone(good), 0),
		"a negative scale": scale(-1), "a scale that is no number": scale(nan), "an endless scale": scale(infinity), "a huge scale": scale(maxScale),
		"a value that is no number": plain(nan), "an endless value": plain(-infinity),
	} {
		if err := read(bad); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for n := range good {
		if err := read(good[:n]); !errors.Is(err, ErrDamaged) {
			t.Errorf("the first %d bytes: %v", n, err)
		}
	}
}

// A size may itself come from a damaged file.
func TestImpossibleSizesAreRefused(t *testing.T) {
	t.Parallel()
	const most = math.MaxInt
	for name, ask := range map[string]func(r *Reader) int{
		"bytes below none":    func(r *Reader) int { return len(r.Bytes(-1)) },
		"too many bytes":      func(r *Reader) int { return len(r.Bytes(most)) },
		"floats below none":   func(r *Reader) int { return len(r.Floats(-1)) },
		"floats that wrap":    func(r *Reader) int { return len(r.Floats(most/4 + 2)) },
		"rows below none":     func(r *Reader) int { return len(r.Table(-1, 2).Values()) },
		"no columns":          func(r *Reader) int { return len(r.Table(2, 0).Values()) },
		"columns below none":  func(r *Reader) int { return len(r.Table(2, -4).Values()) },
		"rows that wrap":      func(r *Reader) int { return len(r.Table(most/8+1, 4).Values()) },
		"columns that wrap":   func(r *Reader) int { return len(r.Table(1, most).Values()) },
		"a table past memory": func(r *Reader) int { return len(r.Table(1<<31, 1<<30).Values()) },
	} {
		r := NewReader(make([]byte, 64), "")
		if got := ask(r); got != 0 || !errors.Is(r.Err(), ErrDamaged) {
			t.Errorf("%s: %d values, %v", name, got, r.Err())
		}
		first := r.Err()
		if len(r.Bytes(1)) != 0 || len(r.Floats(1)) != 0 || r.Uint32() != 0 || len(r.Table(1, 1).Values()) != 0 || !errors.Is(r.Finish(), first) {
			t.Errorf("%s: reading went on after the failure", name)
		}
	}
	r := NewReader(nil, "")
	if len(r.Bytes(0)) != 0 || len(r.Floats(0)) != 0 || r.Finish() != nil {
		t.Error("nothing could not be read from nothing")
	}
}

// Storing a table loses at most half a step of each row, and storing it again
// loses nothing more.
func TestStoringATableLosesLittle(t *testing.T) {
	t.Parallel()
	check := func(seed uint64, wide uint8) bool {
		const rows = 4
		columns := int(wide)%40 + 1
		random := rand.New(rand.NewPCG(seed, 2))
		values := make([]float32, rows*columns)
		for i := range values {
			values[i] = float32(random.NormFloat64() * math.Exp(3*random.NormFloat64()))
		}
		clear(values[:columns]) // a row of zeros stays one
		file := AppendTable(nil, values, columns)
		r := NewReader(file, "")
		got := r.Table(rows, columns).Values()
		if r.Finish() != nil || len(got) != len(values) {
			return false
		}
		for i, v := range values {
			row := values[i/columns*columns:][:columns]
			most := max(slices.Max(row), -slices.Min(row))
			if math.Abs(float64(got[i]-v)) > float64(most)/254*1.001 {
				return false
			}
		}
		return bytes.Equal(AppendTable(nil, got, columns), file)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
	// Numbers so small that a float32 has only a few steps left for the scale.
	for _, steps := range []uint32{1, 60, 63, 64, 100, 190, 191, 5000} {
		v := math.Float32frombits(steps)
		r := NewReader(AppendTable(nil, []float32{v, -v}, 2), "")
		if got := r.Table(1, 2).Values(); got[0] < 0 || got[1] > 0 || got[0] != -got[1] {
			t.Errorf("%d steps came back as %v", steps, got)
		}
	}
}

func TestPlainValuesComeBackAsTheyWere(t *testing.T) {
	t.Parallel()
	check := func(values []float32) bool {
		values = slices.DeleteFunc(values, func(v float32) bool { return v != v || math.IsInf(float64(v), 0) })
		r := NewReader(AppendFloats([]byte("x"), values), "x")
		got := r.Floats(len(values))
		return r.Finish() == nil && slices.Equal(got, values)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMakersCannotWriteWhatReadersRefuse(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func(){
		"an uneven table":             func() { AppendTable(nil, make([]float32, 5), 2) },
		"no columns":                  func() { AppendTable(nil, nil, 0) },
		"a table with no number":      func() { AppendTable(nil, []float32{1, nan}, 2) },
		"a table without end":         func() { AppendTable(nil, []float32{1, -infinity}, 2) },
		"a table of enormous numbers": func() { AppendTable(nil, []float32{1e30}, 1) },
		"no number":                   func() { AppendFloats(nil, []float32{nan}) },
		"a number without end":        func() { AppendFloats(nil, []float32{infinity}) },
	} {
		if why, ok := panics(f).(string); !ok || !strings.HasPrefix(why, "smallnet: ") {
			t.Errorf("%s was written, or refused without saying why: %q", name, why)
		}
	}
	table := NewReader(AppendTable(nil, []float32{1, 2}, 1), "").Table(2, 1)
	for _, row := range []int{-1, 2} {
		if panics(func() { table.Row(row, make([]float32, 1)) }) == nil {
			t.Errorf("row %d of 2 was read", row)
		}
	}
}

func squeeze(t testing.TB, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := z.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestInflate(t *testing.T) {
	t.Parallel()
	data := []byte(strings.Repeat("a small net ", 99))
	file := squeeze(t, data)
	got, err := Inflate(bytes.NewReader(file), len(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	altered := slices.Clone(file)
	altered[len(altered)-6] ^= 1 // in the checksum
	for name, bad := range map[string][]byte{"nothing": nil, "no gzip": data, "cut short": file[:len(file)-1], "half": file[:len(file)/2], "a wrong checksum": altered} {
		if _, err := Inflate(bytes.NewReader(bad), len(data)); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, limit := range []int{len(data) - 1, 0, -5} {
		if _, err := Inflate(bytes.NewReader(file), limit); !errors.Is(err, ErrDamaged) {
			t.Errorf("a limit of %d: %v", limit, err)
		}
	}
	broken := errors.New("the disk failed")
	if _, err := Inflate(io.MultiReader(bytes.NewReader(file[:20]), failing{broken}), len(data)); !errors.Is(err, broken) {
		t.Errorf("the cause is missing: %v", err)
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// A small file can unpack to gigabytes.
func TestInflateStopsAtTheLimit(t *testing.T) {
	file := squeeze(t, make([]byte, 64<<20))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := Inflate(bytes.NewReader(file), 1<<16); !errors.Is(err, ErrDamaged) {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
		t.Errorf("refusing it took %d bytes", used)
	}
}

func TestBucketStaysInTheTable(t *testing.T) {
	t.Parallel()
	check := func(clue string, rows uint32) bool {
		rows = max(rows, 1)
		at := Bucket(clue, rows)
		return at < rows && at == Bucket(strings.Clone(clue), rows)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTablesAreSafeToShare(t *testing.T) {
	t.Parallel()
	values := []float32{1, 2, 3, 4, 5, 6}
	table := NewReader(AppendTable(nil, values, 3), "").Table(2, 3)
	want := table.Values()
	done := make(chan bool)
	for range 8 {
		go func() {
			row := make([]float32, 3)
			same := true
			for i := range 500 {
				table.Row(i%2, row)
				same = same && slices.Equal(row, want[i%2*3:][:3])
			}
			done <- same
		}()
	}
	for range 8 {
		if !<-done {
			t.Error("two readers got in each other's way")
		}
	}
}

// FuzzReader asks for parts in an order and of sizes the fuzzer picks. No
// answer may be longer than the file or hold anything but numbers.
func FuzzReader(f *testing.F) {
	good := AppendFloats(AppendTable([]byte("n"), []float32{1, 2, 3, 4}, 2), []float32{5})
	f.Add(good, []byte{2, 130, 130, 1, 129, 129})
	f.Add([]byte("n"), []byte{2, 1, 1})
	f.Add(squeeze(f, good), []byte{3, 0, 0, 0, 132, 129})
	f.Fuzz(func(t *testing.T, data, plan []byte) {
		if inflated, err := Inflate(bytes.NewReader(data), 1<<16); err == nil && len(inflated) <= 1<<16 {
			data = inflated
		} else if err != nil && !errors.Is(err, ErrDamaged) {
			t.Fatal(err)
		}
		r := NewReader(data, "n")
		for ; len(plan) >= 3 && r.Err() == nil; plan = plan[3:] {
			a, b := int(plan[1])-128, int(plan[2])-128
			var values []float32
			switch plan[0] % 4 {
			case 0:
				if got := r.Bytes(a * b); len(got) > len(data) {
					t.Fatalf("%d bytes from %d", len(got), len(data))
				}
			case 1:
				values = r.Floats(a * b)
			case 2:
				values = r.Table(a, b).Values()
			case 3:
				r.Uint32()
			}
			if len(values) > len(data) {
				t.Fatalf("%d values from %d bytes", len(values), len(data))
			}
			for _, v := range values {
				if v != v || math.IsInf(float64(v), 0) {
					t.Fatalf("read %v", v)
				}
			}
		}
		if err := r.Finish(); err != nil && !errors.Is(err, ErrDamaged) {
			t.Fatal(err)
		}
	})
}

func BenchmarkRow(b *testing.B) {
	values := make([]float32, 1024*256)
	for i := range values {
		values[i] = float32(i % 251)
	}
	table := NewReader(AppendTable(nil, values, 256), "").Table(1024, 256)
	out := make([]float32, 256)
	b.SetBytes(256)
	for i := 0; b.Loop(); i++ {
		table.Row(i%1024, out)
	}
}
