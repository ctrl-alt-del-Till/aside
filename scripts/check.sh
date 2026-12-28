#!/usr/bin/env bash
# Prüfung vor jedem Push und in CI: Geheimnisse, statische Analyse,
# Schwachstellen, Tests und Build. Bestehende Funde stehen in .ci/ und
# .gitleaks-baseline.json; nur neue Funde lassen die Prüfung scheitern.
#
#   scripts/check.sh                 alles (wie CI)
#   scripts/check.sh --range A..B    gitleaks nur für diese Commits (pre-push)
#
# Datenbanktests laufen mit TEST_DATABASE_URL (Name muss auf _test enden),
# sonst werden sie übersprungen; in CI ist REQUIRE_DB_TESTS=1 gesetzt.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
RANGE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --range) RANGE="$2"; shift 2 ;;
    *) echo "Unbekannte Option: $1" >&2; exit 2 ;;
  esac
done

export PATH="$PATH:$(go env GOPATH 2>/dev/null)/bin"
FAILED=()
step() { printf '\n== %s\n' "$1"; }
fail() { FAILED+=("$1"); printf 'FEHLER: %s\n' "$1"; }

need() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "Werkzeug fehlt: $1. Installieren mit scripts/install-tools.sh" >&2
    exit 2
  fi
}
for t in go node npm gitleaks staticcheck govulncheck; do need "$t"; done

step "gitleaks (Geheimnisse)"
GL_ARGS=(git --no-banner --redact --baseline-path "$ROOT/.gitleaks-baseline.json" --exit-code 1)
if [ -n "$RANGE" ]; then
  GL_ARGS+=(--log-opts="$RANGE")
fi
(cd "$ROOT" && gitleaks "${GL_ARGS[@]}" .) || fail "gitleaks: neues mögliches Geheimnis"

step "go vet"
(cd "$ROOT/backend" && go vet ./...) || fail "go vet"

step "staticcheck (neue Funde gegenüber .ci/staticcheck-baseline.txt)"
SC_NOW="$(mktemp)"
(cd "$ROOT/backend" && staticcheck -f text ./... 2>&1) | sed -E 's/^([^:]+):[0-9]+:[0-9]+: /\1: /' | sort > "$SC_NOW"
SC_NEW="$(comm -13 "$ROOT/.ci/staticcheck-baseline.txt" "$SC_NOW")"
SC_GONE="$(comm -23 "$ROOT/.ci/staticcheck-baseline.txt" "$SC_NOW" | wc -l)"
echo "Bestehende Funde: $(wc -l < "$ROOT/.ci/staticcheck-baseline.txt"), davon behoben: $SC_GONE"
if [ -n "$SC_NEW" ]; then
  echo "$SC_NEW"
  fail "staticcheck: neue Funde"
fi
rm -f "$SC_NOW"

step "govulncheck"
(cd "$ROOT/backend" && govulncheck ./...) || fail "govulncheck: Schwachstelle im erreichbaren Code"

step "npm audit"
(cd "$ROOT/frontend" && npm audit --audit-level=low) || fail "npm audit"

step "Go-Tests"
(cd "$ROOT/backend" && go test -count=1 -p 1 ./...) || fail "go test"

step "Vitest"
(cd "$ROOT/frontend" && npm test --silent) || fail "vitest"

step "Build"
(cd "$ROOT/backend" && go build -o /dev/null . && go build ./...) || fail "go build"
(cd "$ROOT/frontend" && npm run build --silent) || fail "npm run build"
git -C "$ROOT" checkout -q -- frontend/tsconfig.tsbuildinfo 2>/dev/null || true

if [ ${#FAILED[@]} -gt 0 ]; then
  printf '\nPrüfung fehlgeschlagen:\n'
  printf ' - %s\n' "${FAILED[@]}"
  exit 1
fi
printf '\nAlle Prüfungen bestanden.\n'
