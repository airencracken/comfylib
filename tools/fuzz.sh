#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Run every Fuzz target in the module for a while each.
# Usage: tools/fuzz.sh [FUZZTIME] [I/N]   (default 10s; any go test -fuzztime value)
#
# With I/N, run only the targets whose position in the module, counted from
# 0, leaves remainder I when divided by N. Shards 0/N to N-1/N together run
# every target exactly once, each for the full FUZZTIME, so CI can spread the
# work over parallel jobs without fuzzing any target for less time.
#
# Each command checks its own status; a failure stops the run at once.

fuzztime=${1:-10s}
shard=${2:-0/1}
bad_shard() {
	echo "shard must be I/N with 0 <= I < N, got: $shard" >&2
	exit 2
}
case $shard in
	*/*) ;;
	*) bad_shard ;;
esac
index=${shard%%/*}
count=${shard#*/}
# Plain decimal numbers of at most four digits, without leading zeros.
for number in "$index" "$count"; do
	case $number in
		'' | *[!0123456789]* | 0?* | ?????*) bad_shard ;;
	esac
done
if [ "$index" -ge "$count" ]; then
	bad_shard
fi
# One go test -list builds every test binary in parallel. It prints each
# package's test names, then an "ok" line naming that package.
listing=$(go test -list '^Fuzz' ./...) || exit 1
found=0
ran=0
pending=
while IFS= read -r line; do
	case $line in
		Fuzz*) pending="$pending $line" ;;
		ok*)
			set -- $line
			package=$2
			for target in $pending; do
				position=$found
				found=$((found + 1))
				if [ $((position % count)) -ne "$index" ]; then
					continue
				fi
				ran=$((ran + 1))
				echo "fuzzing $package $target for $fuzztime"
				go test -run '^$' -fuzz "^$target\$" -fuzztime "$fuzztime" "$package" </dev/null || exit 1
			done
			pending=
			;;
	esac
done <<LISTING
$listing
LISTING
if [ "$found" -eq 0 ]; then
	echo 'no fuzz targets found' >&2
	exit 1
fi
echo "$ran of $found fuzz targets passed in shard $shard"
