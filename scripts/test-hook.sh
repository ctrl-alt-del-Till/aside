#!/usr/bin/env bash
# Tests für .githooks/pre-push in einem Wegwerf-Repo (mit eigenem Remote).
# Der Hook ruft dort scripts/check.sh auf; im Test ist das ein Stub, der die
# echte check.sh mit --nur-geheimnisse startet (gitleaks und private Daten).
# Testwerte werden zur Laufzeit zusammengesetzt, damit dieses Skript selbst
# keine Treffer für gitleaks oder check-private.sh enthält.
set -uo pipefail

SRC="$(cd "$(dirname "$0")/.." && pwd)"
NOREPLY="73937489+ctrl-alt-del-Till@users.noreply.github.com"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
PASS=0
FAILS=()

export GIT_CONFIG_NOSYSTEM=1 HOME="$TMP/home"
mkdir -p "$HOME"
git config --global init.defaultBranch main
git config --global user.name Till
git config --global user.email "$NOREPLY"
git config --global advice.detachedHead false

setup() {
  rm -rf "$TMP/remote.git" "$TMP/w"
  git init -q --bare "$TMP/remote.git"
  git init -q "$TMP/w"
  cd "$TMP/w" || exit 2
  mkdir -p .githooks scripts .ci
  cp "$SRC/.githooks/pre-push" .githooks/
  cp "$SRC/scripts/check.sh" scripts/check-real.sh
  cp "$SRC/scripts/check-private.sh" scripts/
  printf '#!/usr/bin/env bash\nexec "$(dirname "$0")/check-real.sh" --nur-geheimnisse "$@"\n' > scripts/check.sh
  chmod +x .githooks/pre-push scripts/*.sh
  echo '[]' > .gitleaks-baseline.json
  : > .ci/privat-ausnahmen.txt
  echo start > a.txt
  git add -A && git commit -qm start
  git remote add origin "$TMP/remote.git"
  git push -q origin main 2>/dev/null
}

commit_file() { # datei inhalt nachricht
  printf '%s\n' "$2" > "$1"
  git add "$1" && git commit -qm "$3"
}

# hook "<local_ref> <local_sha> <remote_ref> <remote_sha>" …  → Ausgabe in $OUT, Code in $RC
hook() {
  OUT="$(printf '%s\n' "$@" | .githooks/pre-push origin "$TMP/remote.git" 2>&1)"
  RC=$?
}

expect() { # name erwarteter_code(0|fail) muster
  local ok=1
  if [ "$2" = 0 ]; then [ "$RC" -eq 0 ] || ok=0; else [ "$RC" -ne 0 ] || ok=0; fi
  if [ -n "${3:-}" ] && ! grep -qF -- "$3" <<<"$OUT"; then ok=0; fi
  if [ "$ok" -eq 1 ]; then
    PASS=$((PASS + 1)); echo "ok   $1"
  else
    FAILS+=("$1"); echo "FEHL $1 (Code $RC)"; sed 's/^/     | /' <<<"$OUT"
  fi
}

ZERO=0000000000000000000000000000000000000000
fake_token() { printf 'gh%s_%s' p "$(head -c 200 /dev/urandom | tr -dc 'A-Za-z0-9' | head -c 36)"; }

# 1. Sauberer Commit wird durchgelassen
setup; base=$(git rev-parse HEAD)
commit_file b.txt hallo "sauber"
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main $base"
expect "sauberer Commit" 0

# 2. Falsche Adresse im eigenen Commit
setup; base=$(git rev-parse HEAD)
printf 'x\n' > b.txt; git add b.txt
git -c user.email=privat@example.com commit -qm "falsche Adresse"
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main $base"
expect "falsche Adresse" fail "Adresse ist nicht $NOREPLY"

# 3. Fremder Autor ohne noreply-Adresse
setup; base=$(git rev-parse HEAD)
printf 'y\n' > b.txt; git add b.txt
git -c user.name=Jemand -c user.email=jemand@example.com commit -qm "fremde Adresse"
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main $base"
expect "fremde Adresse" fail "keine noreply-Adresse"

# 4. Stand auf dem Server lokal unbekannt
setup
commit_file b.txt hallo "neu"
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main 1234567890abcdef1234567890abcdef12345678"
expect "unbekannter Stand" fail "lokal unbekannt"

# 5. Zwei Branches: das Geheimnis liegt nur im zweiten Bereich
setup; c0=$(git rev-parse HEAD)
commit_file secret.txt "token = $(fake_token)" "Geheimnis"
commit_file secret.txt "entfernt" "Geheimnis entfernt"; c1=$(git rev-parse HEAD)
git push -q origin "$c1:refs/heads/a" "$c0:refs/heads/b" 2>/dev/null && git fetch -q origin
commit_file c.txt sauber "sauber"; c2=$(git rev-parse HEAD)
hook "refs/heads/a $c2 refs/heads/a $c1" "refs/heads/b $c2 refs/heads/b $c0"
expect "zwei Branches, Geheimnis im zweiten" fail "gitleaks $c0..$c2: neues mögliches Geheimnis"
hook "refs/heads/a $c2 refs/heads/a $c1"
expect "zwei Branches, nur sauberer Bereich" 0

# 6. Zwei Branches, einer zeigt nicht auf den ausgecheckten Commit
hook "refs/heads/a $c2 refs/heads/a $c1" "refs/heads/b $c1 refs/heads/b $c0"
expect "Branch nicht ausgecheckt" fail "nicht ausgecheckt"

# 7. Uncommittete Änderung und neue Datei
setup; base=$(git rev-parse HEAD)
commit_file b.txt hallo "neu"; head=$(git rev-parse HEAD)
echo geändert >> a.txt
hook "refs/heads/main $head refs/heads/main $base"
expect "uncommittete Änderung" fail "uncommittete"
git checkout -q -- a.txt; echo neu > neu.txt
hook "refs/heads/main $head refs/heads/main $base"
expect "neue Datei" fail "uncommittete"
rm neu.txt

# 8. Private Daten im gepushten Bereich (Adresse und Datei)
setup; base=$(git rev-parse HEAD)
commit_file notiz.txt "nas unter 192.168.$((RANDOM % 200)).7" "Adresse"
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main $base"
expect "private Adresse" fail "Adresse: 192.168."
setup; base=$(git rev-parse HEAD)
git config user.email "$NOREPLY"; printf 'X=1\n' > .env; git add -f .env; git commit -qm env
hook "refs/heads/main $(git rev-parse HEAD) refs/heads/main $base"
expect ".env-Datei" fail ".env: verbotene Datei"

# 9. Neuer Branch: geprüft wird ab origin/main
setup
git checkout -q -b neu; commit_file d.txt "token = $(fake_token)" "Geheimnis im neuen Branch"
hook "refs/heads/neu $(git rev-parse HEAD) refs/heads/neu $ZERO"
expect "neuer Branch mit Geheimnis" fail "gitleaks"

echo
echo "Hook-Tests: $PASS bestanden, ${#FAILS[@]} fehlgeschlagen"
[ ${#FAILS[@]} -eq 0 ]
