#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
group="${1:-all}"
case "$group" in
  config) pattern='^TestConfig' ;;
  filesystem) pattern='^TestFilesystem' ;;
  oauth) pattern='^TestOAuth' ;;
  oauth-storage) pattern='^TestOAuthPersistence' ;;
  tools) pattern='^TestTools' ;;
  batch-write) pattern='^TestTools(BatchWrite|WriteToolAnnotations)' ;;
  http) pattern='^TestHTTP' ;;
  diagnostics) pattern='^TestHTTP(ExpiredOAuthChallenge|Diagnostics)' ;;
  i18n) pattern='^TestHTTPLanguage' ;;
  tunnel) pattern='^TestTunnel' ;;
  launcher) pattern='^TestLauncher' ;;
  compatibility) pattern='^TestCompatibility' ;;
  audit) pattern='^TestAudit' ;;
  all) pattern='^Test' ;;
  *) echo "Groups: config filesystem oauth oauth-storage tools batch-write http diagnostics i18n tunnel launcher compatibility audit all" >&2; exit 2 ;;
esac
go test -race -count=1 -timeout=90s -run "$pattern" ./internal/bridge
