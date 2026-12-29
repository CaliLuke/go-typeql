#!/usr/bin/env bash
# Quality gates for day-to-day development. Tests run for unit packages
# (ast/, given/, gotype/, tqlgen/, cmd/, internal/) only — driver/ needs CGo + built Rust lib, which
# is the province of release-checks and `make test-integration`. Lint also covers driver/ and the
# integration-tagged test files when the Rust lib is built.
#
# Usage:
#   ./check.sh          run all gates
#   ./check.sh --fix    auto-format (goimports -w) then run gates
set -euo pipefail

FIX="${1:-}"
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

PKG_DIRS=(ast given gotype tqlgen cmd internal)
UNIT_PKGS=()
for dir in "${PKG_DIRS[@]}"; do UNIT_PKGS+=("./$dir/..."); done
STATICCHECK_BIN="${STATICCHECK_BIN:-$HOME/go/bin/staticcheck}"

# TypeQL syntax gate: the test suites validate generated TypeQL with the
# official typeql-check CLI (typedb/typedb-tools) when it is installed.
# When present, make the assertions mandatory so they can't silently skip.
TYPEQL_CHECK_BIN="${TYPEQL_CHECK:-$(command -v typeql-check 2>/dev/null || true)}"
if [ -z "$TYPEQL_CHECK_BIN" ] && [ -x "$HOME/go/bin/typeql-check" ]; then
  TYPEQL_CHECK_BIN="$HOME/go/bin/typeql-check"
fi
if [ -n "$TYPEQL_CHECK_BIN" ]; then
  export TYPEQL_CHECK_REQUIRED=1
  echo "typeql-check: $TYPEQL_CHECK_BIN (TypeQL syntax gates active)"
else
  echo "typeql-check: not found — TypeQL syntax assertions will be skipped"
  echo "              install with: make install-typeql-check"
fi

FAILED=()
run_gate() {
  local name="$1"; shift
  echo ""
  echo "▶  $name"
  if "$@"; then return 0; else FAILED+=("$name"); return 0; fi
}

echo "══════════════════════════════════════"
echo "  Go Quality Gates (unit scope)"
echo "══════════════════════════════════════"

# A tool can report a parse error on stderr and still exit with status zero.
expect_silence() {
  local output
  if ! output=$("$@" 2>&1) || [ -n "$output" ]; then
    printf '%s\n' "$output"
    return 1
  fi
}

if [ "$FIX" = "--fix" ]; then
  run_gate "goimports (write)" goimports -w "${PKG_DIRS[@]}"
else
  run_gate "goimports (check)" expect_silence goimports -l "${PKG_DIRS[@]}"
fi

run_gate "go build" go build "${UNIT_PKGS[@]}"
run_gate "go vet" go vet "${UNIT_PKGS[@]}"

run_gate "go mod tidy (drift)" go mod tidy -diff

if [ "$FIX" = "--fix" ]; then
  run_gate "golangci-lint" golangci-lint run --fix
else
  run_gate "golangci-lint" golangci-lint run
fi

run_gate "staticcheck" "$STATICCHECK_BIN" "${UNIT_PKGS[@]}"

# Tagged sources: driver/ and the integration test files only compile with
# cgo,typedb,integration, so the gates above never see them. Lint them (tests
# included) when the Rust FFI library is built.
TAGS="cgo,typedb,integration"
TAGGED_PKGS=(./ast/... ./driver/... ./gotype/...)
if [ -f driver/rust/target/release/libtypedb_go_ffi.a ]; then
  run_gate "go vet ($TAGS)" go vet -tags "$TAGS" "${TAGGED_PKGS[@]}"
  run_gate "golangci-lint ($TAGS)" golangci-lint run --build-tags "$TAGS" "${TAGGED_PKGS[@]}"
  run_gate "staticcheck ($TAGS)" "$STATICCHECK_BIN" -tags "$TAGS" "${TAGGED_PKGS[@]}"
else
  echo ""
  echo "▶  tagged lint ($TAGS): skipped — run make build-rust first"
fi

run_gate "go test (-race)" go test -race "${UNIT_PKGS[@]}" -timeout 180s

# Limit the blocking complexity and duplication checks to production code.
NON_TEST_GO=()
while IFS= read -r -d '' file; do
  NON_TEST_GO+=("$file")
done < <(find "${PKG_DIRS[@]}" -name '*.go' ! -name '*_test.go' -print0)

run_gate "gocyclo (>20, non-test)" expect_silence gocyclo -over 20 "${NON_TEST_GO[@]}"
run_gate "dupl (>=75 tokens, non-test)" expect_silence dupl -plumbing -threshold 75 "${NON_TEST_GO[@]}"

# Tracked metrics — include tests, not blocking.
set +e
echo ""
echo "── reports (non-blocking) ─────────────"
dgroups=$(dupl -threshold 50 "${PKG_DIRS[@]}" | grep -c '^found')
echo "  dupl @50 (all):     $dgroups clone groups"
cyc=$(gocyclo -over 15 "${PKG_DIRS[@]}" | wc -l | tr -d ' ')
echo "  gocyclo >15 (all):  $cyc functions"
set -e

echo ""
echo "══════════════════════════════════════"
if [ "${#FAILED[@]}" -eq 0 ]; then
  echo "  All gates passed"
else
  echo "  ${#FAILED[@]} gate(s) failed:"
  for name in "${FAILED[@]}"; do echo "     - $name"; done
  exit 1
fi
echo "══════════════════════════════════════"
