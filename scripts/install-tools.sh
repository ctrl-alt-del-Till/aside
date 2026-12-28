#!/usr/bin/env bash
# Werkzeuge für scripts/check.sh in festen Versionen (wie CI).
set -euo pipefail
go install github.com/zricethezav/gitleaks/v8@v8.30.1
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
git config core.hooksPath .githooks
echo "Werkzeuge installiert, pre-push-Hook aktiv (core.hooksPath=.githooks)."
