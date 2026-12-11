#!/bin/sh
# Repo-level line coverage of the production source this repository ships: the
# Go packages under cmd, internal and pkg, plus the browser shell modules the
# BFF serves. Test code and acceptance fixtures are outside the denominator; a
# shell module no case loads still counts, with every line uncovered.
#
# The gate compares the unrounded covered/total lines, so 79.99% fails and
# exactly 80% passes. Neither suite here needs a control plane.
set -eu

cd "$(dirname "$0")/.."

COVERAGE_MIN=${COVERAGE_MIN:-80}
COVERAGE_PROFILE=${COVERAGE_PROFILE:-coverage.out}
COVERAGE_JS_PROFILE=${COVERAGE_JS_PROFILE:-coverage-js.lcov}
COVERAGE_PKGS=${COVERAGE_PKGS:-"./cmd/... ./internal/... ./pkg/..."}
GO=${GO:-go}
JS=${JS:-node}

# --test-coverage-include-all keeps modules no case loads in the report; it
# exists from Node 24.23 and 26.7 on.
if ! "$JS" --help 2>&1 | grep -q -- '--test-coverage-include-all'; then
	echo "coverage needs Node 24.23+ or 26.7+ for --test-coverage-include-all" >&2
	exit 1
fi

# The shell cases assert UTC timestamps; pin the zone so the suite is
# reproducible outside a UTC host.
TZ=UTC "$JS" --test --experimental-test-coverage --test-coverage-include-all \
	--test-coverage-include='pkg/bff/assets/shell/**' \
	--test-reporter=lcov --test-reporter-destination="$COVERAGE_JS_PROFILE" \
	tests/shell/*.test.js

pkg_list=$("$GO" list $COVERAGE_PKGS | paste -sd, -)
"$GO" test $COVERAGE_PKGS -count=1 -coverpkg="$pkg_list" -coverprofile="$COVERAGE_PROFILE"

go_counts=$(awk '
NR > 1 {
	loc = $1
	separator = index(loc, ":")
	file = substr(loc, 1, separator - 1)
	range = substr(loc, separator + 1)
	split(range, ends, ",")
	split(ends[1], start, ".")
	split(ends[2], stop, ".")
	for (line = start[1] + 0; line <= stop[1] + 0; line++) {
		key = file ":" line
		if (!(key in total)) { total[key] = 1; go_total++ }
		if ($3 + 0 > 0 && !(key in hit)) { hit[key] = 1; go_hit++ }
	}
}
END { print go_hit + 0, go_total + 0 }
' "$COVERAGE_PROFILE")

js_counts=$(awk -F: '
/^DA:/ {
	split($2, fields, ",")
	js_total++
	if (fields[2] + 0 > 0) js_hit++
}
END { print js_hit + 0, js_total + 0 }
' "$COVERAGE_JS_PROFILE")

set -- $go_counts
go_hit=$1
go_total=$2
set -- $js_counts
js_hit=$1
js_total=$2

hit=$((go_hit + js_hit))
total=$((go_total + js_total))
percent=$(awk -v hit="$hit" -v total="$total" 'BEGIN { printf "%.2f", 100 * hit / total }')

echo "go lines:      $go_hit/$go_total"
echo "shell lines:   $js_hit/$js_total"
echo "repo coverage: $hit/$total = ${percent}% (gate ${COVERAGE_MIN}%)"

if ! awk -v hit="$hit" -v total="$total" -v min="$COVERAGE_MIN" 'BEGIN { exit !(hit * 100 >= min * total) }'; then
	echo "repo coverage ${hit}/${total} = ${percent}% is below the ${COVERAGE_MIN}% gate" >&2
	exit 1
fi
