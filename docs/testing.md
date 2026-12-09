# Testing

Use isolated directories and synthetic credentials. Never attach an automated test browser to a real Google account.

## Go test groups

Go 1.26.3 or later is required. Run the group relevant to your change:

```bash
bash scripts/test.sh config
bash scripts/test.sh filesystem
bash scripts/test.sh oauth
bash scripts/test.sh oauth-storage
bash scripts/test.sh tools
bash scripts/test.sh batch-write
bash scripts/test.sh http
bash scripts/test.sh diagnostics
bash scripts/test.sh tunnel
bash scripts/test.sh launcher
bash scripts/test.sh compatibility
bash scripts/test.sh audit
bash scripts/test.sh i18n
```

The script enables the race detector. Tests use temporary directories and generated credentials. `go vet ./...` and `bash scripts/build.sh` check static issues and Windows/Linux builds. `all` is available for broad validation but is unnecessary for every small change.

For Linux containers, mount a disposable source checkout, exclude live configuration, and apply limits:

```bash
docker run --rm --cpus=4 --memory=3g --pids-limit=256 \
  -v "$PWD:/workspace" -w /workspace \
  golang:1.26-bookworm bash scripts/test.sh http
```

The launcher group uses a synthetic ngrok process and local HTTP/ZIP fixtures. It covers download failure and archive handling, actual URL persistence before serving, existing workspace preservation, duplicate startup, admin stop, cancellation, and token redaction. No public tunnel or real account is used. On Windows, run go test -count=1 -timeout=90s -run ^TestLauncher ./internal/bridge to also exercise native process cleanup and the PowerShell 5 launcher in a path containing spaces and Chinese characters.

## UI and language tests

Node.js and jsdom are development-only dependencies:

```bash
npm install --prefix .test-deps jsdom
JSDOM_MODULE="$PWD/.test-deps/node_modules/jsdom" node scripts/ui-test.cjs
JSDOM_MODULE="$PWD/.test-deps/node_modules/jsdom" node scripts/i18n-test.cjs
```

These tests do not launch a browser. They cover permissions, approvals, credential visibility, audit filtering, escaping, language preferences, unsaved forms, and preservation of user-controlled data. Changing language must not save settings or approve commands.

## Windows-specific checks

Use native Windows temporary directories, rather than Linux emulation:

```bash
go test -count=1 -timeout=90s \
  -run '^TestWindowsNativeGitBash$|^TestOAuthPersistenceProcessRestart$' ./internal/bridge
```

The process test starts hidden synthetic servers on temporary loopback ports and verifies persistence after forced termination. It does not access project files or a real account.

## Optional browser tests

`TestBrowserOAuthCallbackNavigation` is opt-in. It uses isolated test HTTPS origins to validate consent, same-origin return tickets, navigation, and CSP. Set `WEBGEMINI_BROWSER_TESTS=1` and point `PLAYWRIGHT_MODULE` at a test-only Playwright installation. Ordinary runs skip it.

## Pi fixtures

`scripts/pi-oracle.cjs` generates fixtures from pinned upstream files and `diff` 8.0.4. `third_party/pi/reference.json` records upstream hashes. Normal Go compatibility tests use checked-in fixtures; regeneration requires Node.js and the specified test dependencies.

## Publication checks

Run `python scripts/check-publication.py --ref HEAD` against the exact history to publish, then run a separate redacted secret scan with a tool such as Gitleaks. Check commit identities as well as file contents. Never publish backup refs, runtime data, or screenshots of live credentials. Automated scans complement manual review; they cannot prove that all private information has been detected.
