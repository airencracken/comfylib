# Small nets

`smallnet` holds what apps with small neural nets have in common: the form
their numbers are stored in and how to read it back safely. It uses only the
standard library.

The nets stay in the apps, with their word lists, layers, thresholds and
training. So does the arithmetic of each net. Two loops that look alike can
add in a different order, and then a trained net gives slightly different
answers.

## Reading a net

```go
data, err := smallnet.Inflate(file, 16<<20) // when it is gzipped
r := smallnet.NewReader(data, "example net 1\n")
words := r.Table(1<<16, 32)
bias := r.Floats(32)
if err := r.Finish(); err != nil {
	return nil, fmt.Errorf("read the example net: %w", err)
}
```

Ask for the parts in the order they were written, then call `Finish` once,
before using any of them. After a failure every part is empty, and `Finish`
returns the first failure. All failures match `smallnet.ErrDamaged`:

- a file that is cut short, too long or starts with another header;
- a scale below 0 or of 1,000,000 and more;
- infinities and values that are not numbers;
- with `Inflate`, a wrong checksum or more bytes than the limit.

A net without a header takes `""`. A new net should have one, with a version
in it. `Bytes` and `Uint32` read what else an app stores, such as a word list.
Check a count from a file against a limit of your own before making room for
it.

`Reader` checks the form of a file, not where it comes from. A changed file
in the right form still loads, so take nets only from a source you trust.

## Tables

`Table` keeps one byte a value, and a scale for each row. `Row` unpacks one
row, for a large table of which each run needs little. `Values` unpacks
everything, which takes four times the memory and is faster to work with.

`Bucket` picks a row for a word or another clue by its CRC-32. It never
changes, because trained nets depend on it.

## Making a net

`AppendTable` and `AppendFloats` write what `Table` and `Floats` read. They
are for training programs, not for a running app: they panic on values that
could not be read back.
