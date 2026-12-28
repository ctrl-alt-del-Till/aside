#!/usr/bin/env bash
# Sucht in Commits nach privaten Daten, die nie ins öffentliche Repo gehören:
#   - Dateien: .env, Sicherungen, Exporte, Datenbank-Dumps, Uploads
#   - Inhalte, Commit-Nachrichten, Autor und Committer: Tailscale-Namen (ts.net), Adressen aus
#     192.168.0.0/16 und 100.64.0.0/10 (Tailscale), E-Mail-Adressen
#
#   scripts/check-private.sh              ganze Historie von HEAD
#   scripts/check-private.sh A..B [C..D]  nur diese Commits (pre-push)
#
# Nicht privat und daher immer erlaubt: GitHub-noreply-Adressen,
# noreply@anthropic.com (Co-Authored-By) und die reservierten Beispiel-Domains
# (example.com/.net/.org, .example, .invalid, .test, .localhost, RFC 2606).
# Alles andere nur einzeln in .ci/privat-ausnahmen.txt, mit Begründung:
#   pfad | treffer | Begründung        (treffer "(Datei)" für Dateinamen)
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel)"
EXC="$ROOT/.ci/privat-ausnahmen.txt"
cd "$ROOT"

if [ $# -eq 0 ]; then set -- HEAD; fi

NAME_RE='(^|/)\.env($|\.)|(^|/)backups?/|(^|/)uploads/|(^|/)aside-[^/]*\.(json|csv)$|\.csv$|\.(sql|dump|pgdump|bak|sqlite3?|db)(\.(gz|zip|xz|bz2|zst))?$'
NAME_OK='(^|/)\.env\.example$'
HOST_RE='([A-Za-z0-9-]+\.)+ts\.net'
IP_RE='192\.168\.[0-9]{1,3}\.[0-9]{1,3}|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.[0-9]{1,3}\.[0-9]{1,3}'
MAIL_RE='[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}'
MAIL_OK='@users\.noreply\.github\.com$|^noreply@github\.com$|noreply@anthropic\.com$|@([A-Za-z0-9-]+\.)*example\.(com|net|org)$|\.(example|invalid|test|localhost)$'

# Ausnahmen laden und prüfen: jede braucht eine Begründung
declare -A ALLOW=()
if [ -f "$EXC" ]; then
  n=0
  while IFS= read -r line || [ -n "$line" ]; do
    n=$((n + 1))
    case "$line" in ''|'#'*) continue ;; esac
    IFS='|' read -r p m why <<<"$line"
    p="$(echo "$p" | xargs)"; m="$(echo "$m" | xargs)"; why="$(echo "${why:-}" | xargs)"
    if [ -z "$p" ] || [ -z "$m" ] || [ -z "$why" ]; then
      echo "check-private: $EXC Zeile $n: Format 'pfad | treffer | Begründung'" >&2
      exit 2
    fi
    ALLOW["$p|$m"]=1
  done <"$EXC"
fi

FOUND=0
report() { # pfad treffer art
  [ -n "${ALLOW["$1|$2"]:-}" ] && return 0
  echo "  $1: $3: $2"
  FOUND=1
}

for scope in "$@"; do
  # Dateinamen, die in diesen Commits angelegt oder geändert werden
  while IFS= read -r f; do
    [ -z "$f" ] && continue
    if echo "$f" | grep -qiE "$NAME_RE" && ! echo "$f" | grep -qiE "$NAME_OK"; then
      report "$f" "(Datei)" "verbotene Datei"
    fi
  done < <(git log --format= --name-only --diff-filter=AMRC "$scope" | sort -u)

  # Hinzugefügte Zeilen mit Pfad, danach die Commit-Nachrichten
  while IFS=$'\t' read -r f text; do
    [ "$f" = ".ci/privat-ausnahmen.txt" ] && continue # enthält die Treffer selbst
    while IFS= read -r m; do
      [ -n "$m" ] && report "$f" "$m" "Adresse"
    done < <(printf '%s\n' "$text" | grep -oE "$HOST_RE|$IP_RE" || true)
    while IFS= read -r m; do
      [ -z "$m" ] && continue
      echo "$m" | grep -qiE "$MAIL_OK" || report "$f" "$m" "E-Mail-Adresse"
    done < <(printf '%s\n' "$text" | grep -oE "$MAIL_RE" || true)
  done < <(
    {
      git log -p --format= --no-color --no-ext-diff -U0 --diff-filter=AMRC "$scope" |
        awk '/^\+\+\+ /{f=substr($0,7); next} /^\+/{print f "\t" substr($0,2)}'
      git log --format=%B "$scope" | sed 's/^/(Commit-Nachricht)\t/'
      git log --format='(Autor/Committer)%x09%ae%n(Autor/Committer)%x09%ce' "$scope"
    } | grep -iE "$HOST_RE|$IP_RE|@" || true
  )
done

if [ "$FOUND" -ne 0 ]; then
  echo "check-private: private Daten gefunden (Ausnahmen einzeln in .ci/privat-ausnahmen.txt)" >&2
  exit 1
fi
echo "check-private: keine privaten Daten gefunden"
