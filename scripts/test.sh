#!/usr/bin/env bash
# Runs go test and says what a green run usually hides: which tests skipped, and
# why.
#
#   scripts/test.sh [go test flags] PACKAGE...
#
# Prints a line per package as it ends, then the output of every test that
# failed or never finished, then each skipped test with its reason. Exits with
# the code of go test. Needs jq; works with the Bash 3.2 of macOS.
#
# -count=1 does more than force a fresh run. For its result cache, go test goes
# through every path a test looked at, and the tests of internal/plugin look at
# 26 million: that took longer than the tests.
set -euo pipefail

[ $# -ge 1 ] || { sed -n '5s/^# *//p' "$0" >&2; exit 2; }
command -v jq >/dev/null || { echo "test.sh needs jq" >&2; exit 2; }

events=$(mktemp "${TMPDIR:-/tmp}/go-test.XXXXXX")
trap 'rm -f "$events"' EXIT

code=0
go test -json -count=1 "$@" | tee "$events" | jq -r --unbuffered '
  select(.Test == null and (.Action == "pass" or .Action == "fail"))
  | "\(if .Action == "pass" then "ok  " else "FAIL" end) \(.Package) \(.Elapsed * 100 | round / 100)s"' || code=$?

jq -rn '
  def lines: split("\n") | map(select(test("^\\s*(=== |--- |$)") | not));
  reduce inputs as $e ({out: {}, result: {}, build: ""};
    ($e.Package // "" | sub("^github.com/est7/skills-switch-tui/"; "")) as $package
    | "\($package) \($e.Test // "")" as $key
    | if $e.Action == "build-output" then .build += $e.Output
      elif $e.Action == "output" then .out[$key] += $e.Output
      elif $e.Action | IN("pass", "fail", "skip") then .result[$key] = $e.Action
      else . end)
  | .result as $result
  | (.build | select(. != "")),
    (.out | to_entries[]
      | select($result[.key] | IN("pass", "skip") | not)
      | "--- \($result[.key] // "never finished"): \(.key)\n\(.value)"),
    (.out | to_entries[]
      | select($result[.key] == "skip" and (.key | endswith(" ") | not))
      | "skipped \(.key): \(.value | lines | map(sub("^\\s*[^ ]+\\.go:[0-9]+: "; "")) | join(" "))"),
    ([$result | to_entries[] | select(.key | test(" [^/]+$")) | .value]
      | "test.sh: top-level tests: \(map(select(. == "pass")) | length) passed, \(map(select(. == "skip")) | length) skipped, \(map(select(. == "fail")) | length) failed")
' "$events"
exit "$code"
