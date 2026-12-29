#!/usr/bin/env bash
# Prüfung vor jedem Push und in CI: Geheimnisse, gofmt, statische Analyse,
# Schwachstellen, Tests und Build. Bestehende gitleaks-Funde stehen in
# .gitleaks-baseline.json; nur neue Funde lassen die Prüfung scheitern.
# staticcheck-Einstellungen: backend/staticcheck.conf.
#
#   scripts/check.sh                          alles (wie CI), ganze Historie
#   scripts/check.sh --range A..B [--range …] gitleaks und private Daten nur
#                                             für diese Commits (pre-push)
#   scripts/check.sh --nur-geheimnisse …      nur gitleaks und private Daten
#
# Datenbanktests laufen mit TEST_DATABASE_URL (Name muss auf _test enden),
# sonst werden sie übersprungen (mit deutlicher Warnung); in CI ist
# REQUIRE_DB_TESTS=1 gesetzt.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
RANGES=()
ONLY_SECRETS=0
while [ $# -gt 0 ]; do
  case "$1" in
    --range) RANGES+=("$2"); shift 2 ;;
    --nur-geheimnisse) ONLY_SECRETS=1; shift ;;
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
need gitleaks
if [ "$ONLY_SECRETS" -eq 0 ]; then
  for t in go node npm staticcheck govulncheck; do need "$t"; done
fi

db_warning() {
  [ -n "${TEST_DATABASE_URL:-}" ] && return 0
  cat <<'WARN'

!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!
!!  ACHTUNG: TEST_DATABASE_URL ist nicht gesetzt.                      !!
!!  Die Datenbanktests werden ÜBERSPRUNGEN und prüfen nichts.          !!
!!  Lokale Test-Datenbank (Name endet auf _test) angeben, siehe README. !!
!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!
WARN
}

GL_ARGS=(git --no-banner --redact --baseline-path "$ROOT/.gitleaks-baseline.json" --exit-code 1)
if [ ${#RANGES[@]} -eq 0 ]; then
  step "gitleaks (Geheimnisse, ganze Historie)"
  (cd "$ROOT" && gitleaks "${GL_ARGS[@]}" .) || fail "gitleaks: neues mögliches Geheimnis"
  step "Private Daten (ganze Historie)"
  "$ROOT/scripts/check-private.sh" || fail "private Daten"
else
  for r in "${RANGES[@]}"; do
    step "gitleaks (Geheimnisse) $r"
    (cd "$ROOT" && gitleaks "${GL_ARGS[@]}" --log-opts="$r" .) || fail "gitleaks $r: neues mögliches Geheimnis"
  done
  step "Private Daten"
  "$ROOT/scripts/check-private.sh" "${RANGES[@]}" || fail "private Daten"
fi

if [ "$ONLY_SECRETS" -eq 1 ]; then
  if [ ${#FAILED[@]} -gt 0 ]; then printf ' - %s\n' "${FAILED[@]}"; exit 1; fi
  exit 0
fi

db_warning

step "Tests des pre-push-Hooks"
"$ROOT/scripts/test-hook.sh" || fail "Hook-Tests"

step "gofmt"
GOFMT_OUT="$(cd "$ROOT/backend" && gofmt -l .)"
if [ -n "$GOFMT_OUT" ]; then
  echo "$GOFMT_OUT"
  fail "gofmt: Dateien nicht formatiert (gofmt -w)"
fi

step "go vet"
(cd "$ROOT/backend" && go vet ./...) || fail "go vet"

step "staticcheck"
(cd "$ROOT/backend" && staticcheck ./...) || fail "staticcheck"

step "govulncheck"
(cd "$ROOT/backend" && govulncheck ./...) || fail "govulncheck: Schwachstelle im erreichbaren Code"

step "npm audit"
(cd "$ROOT/frontend" && npm audit --audit-level=low) || fail "npm audit"

step "Go-Tests"
(cd "$ROOT/backend" && go test -count=1 -p 1 ./...) || fail "go test"

step "Fest eingebaute Texte (Frontend)"
(cd "$ROOT/frontend" && node scripts/find-texts.mjs) || fail "neue fest eingebaute Texte, bitte über src/i18n übersetzen"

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
if [ -z "${TEST_DATABASE_URL:-}" ]; then
  db_warning
  printf '\nAlle Prüfungen bestanden, aber OHNE Datenbanktests.\n'
  exit 0
fi
printf '\nAlle Prüfungen bestanden.\n'
