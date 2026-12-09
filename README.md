# WebGeminiCoding

English | [简体中文](README.zh-CN.md)

A small Go MCP server that lets Gemini on the web work with directories on your computer. The dashboard supports **English and Simplified Chinese**. No Node.js runtime is needed to run the application.

## Features

- Pi-compatible `read`, `write`, `edit`, and `bash` tools, plus `batch_write`.
- Named workspaces with independent read/write permissions and three Bash modes: **Deny**, **Ask every time**, and **Always allow**.
- Windows commands use **Git Bash**, with no PowerShell fallback.
- Bearer authentication and OAuth with PKCE S256, dynamic client registration, refresh, and revocation.
- Encrypted authorization storage that survives normal restarts and updates.
- ngrok/frp config generation and management of tunnel processes started by the app.
- The latest 200 tool calls, grouped by workspace, with bounded and redacted failure summaries.

## Quick start

Requirements: Go **1.26.3 or later** to build from source, and Git Bash for Windows Bash commands.

### Windows one-click startup

Double-click `start.cmd` in the project root. It builds the app if missing or outdated (using your installed Go), locates ngrok or downloads the official Windows ZIP into the private config directory, starts the MCP tunnel, saves its actual HTTPS URL, and starts the app. A previously configured ngrok URL is reused. Open **http://127.0.0.1:8766** and sign in with the Admin key printed in the window.

On first use, paste your [ngrok Authtoken](https://dashboard.ngrok.com/get-started/your-authtoken) when prompted; input is hidden. Later launches reuse the saved token. `NGROK_AUTHTOKEN` can override it. Keep the window open; **Ctrl+C** stops both the app and its ngrok process. The dashboard can also stop/restart the tunnel. A failed launch preserves the previous public URL, and a duplicate launch leaves existing processes alone. Workspaces and credentials are preserved; changing the public URL requires reconnecting Gemini.

Use `start.cmd -DataDirectory C:/private/WebGeminiCoding` for a different private config directory. An existing executable must support `-ngrok`; otherwise Go is needed to rebuild it. You can also run `webgemini.exe -ngrok` directly with a saved token or `NGROK_AUTHTOKEN`. See [ngrok's official Windows download](https://ngrok.com/download/windows) and [agent API](https://ngrok.com/docs/gateway/agent/api).

### Manual startup

Install ngrok or frpc separately for a manually configured public endpoint.

```bash
git clone https://github.com/zaipax/WebGeminiCoding.git
cd WebGeminiCoding
go run ./cmd/webgemini
```

Open **http://127.0.0.1:8766** and enter the **Admin key** printed by the server. This key is separate from MCP client credentials.

1. Add an existing absolute directory, such as `C:/Projects/my-project`, and name it `my-project`.
2. Select read/write permissions and a Bash mode.
3. Save. Workspace changes take effect immediately.

The dashboard follows your browser language. Use **Language / 语言** on the login screen or dashboard to switch languages. The choice is saved in your browser; switching preserves unsaved inputs. OAuth approval pages have separate language links.

| Bash mode | Config value | Behavior |
| --- | --- | --- |
| Deny | `disabled` | Reject commands |
| Ask every time | `approve` | Require local dashboard approval for every command |
| Always allow | `allow` | Execute without individual approval |

New workspaces default to Deny. Both enabled modes require read and write permissions. Changing a workspace invalidates its pending approvals; commands already running are not automatically stopped. Gemini has its own confirmation rules in addition to this server's settings.

## Endpoints and private data

| Endpoint | Default address | Exposure |
| --- | --- | --- |
| Admin dashboard/API | `127.0.0.1:8766` | Local only; never forward this port |
| MCP and OAuth | `127.0.0.1:8765` | Forward through your HTTPS tunnel |

Use the IP address above: the default Host allowlist does not accept `localhost`.

Private data is stored in `%APPDATA%/WebGeminiCoding` on Windows, or `os.UserConfigDir()/WebGeminiCoding` on other platforms. Use `webgemini.exe -data C:/private/WebGeminiCoding` to choose another private location. The directory contains configuration, credentials, encrypted OAuth state, and activity history. It and its parent directories cannot be workspaces. Keep these files private and out of Git.

## Connect Gemini through ngrok

1. Install ngrok and obtain an Authtoken and HTTPS domain from its dashboard.
2. In **Connection**, save the public base URL, such as `https://example.ngrok.app`, without `/mcp`.
3. In **Public tunnel**, select ngrok, set its executable and Authtoken, save, and start it. Alternatively, download the config and run `ngrok start --all --config ngrok.yml`.
4. In Gemini **Settings → Connected Apps**, add `https://example.ngrok.app/mcp`.
5. On this server's OAuth approval page, enter the **Connection approval key** from the local dashboard. **Do not paste this key into Gemini chat.**
6. If dynamic registration is unavailable, enter the OAuth Client ID and Client Secret in Gemini's advanced settings.

Approval returns through a same-origin page before navigating back to Gemini. A manual continuation link is available if automatic navigation is blocked. Gemini custom apps have account and availability restrictions: see [Google's setup guide](https://support.google.com/gemini/answer/17209137) and [OAuth guide](https://developers.google.com/connected-apps/mcp/oauth).

**ngrok's free tier can return a browser warning instead of API JSON for browser-like GET requests.** A client can send `ngrok-skip-browser-warning`; the MCP server cannot add this header before ngrok intercepts it. See [ngrok's documentation](https://ngrok.com/docs/pricing-limits/free-plan-limits#removing-the-interstitial-page). Use an endpoint without an interstitial if your client cannot send that header.

## Connect through frp

1. Prepare an frps server and a domain pointing to it. Enable `vhostHTTPSPort = 443`; the default frpc control port is `7000`.
2. Keep the domain's HTTPS certificate and private key on this computer.
3. Save the HTTPS base URL in **Connection**. In **Public tunnel**, select frp and enter the frpc executable, server, control port, token, certificate, and key paths.
4. Save and start, or download the config and run `frpc -c frpc.toml`.

The config uses frpc's `https2http` plugin to forward HTTPS to `127.0.0.1:8765`. The app manages only processes it starts. One-click startup can download ngrok on Windows; manual mode requires a separate install. It does not configure your server or issue certificates. See [frp HTTPS setup](https://gofrp.org/en/docs/examples/https2http/) and [ngrok config](https://ngrok.com/docs/gateway/agent/config/v3).

## Tool API

Every tool requires a `workspace`. Paths may be relative or absolute, but must remain inside that workspace.

| Tool | Parameters besides `workspace` |
| --- | --- |
| `read` | `path`, optional `offset` and `limit` |
| `write` | `path`, `content` |
| `edit` | `path`, `edits`: array of `{oldText, newText}` |
| `batch_write` | `files`: 1–100 `{path, content}` objects |
| `bash` | `command`, optional positive `timeout` in seconds |

```json
{"name":"read","arguments":{"workspace":"my-project","path":"src/main.go","offset":1,"limit":100}}
```

```json
{"name":"batch_write","arguments":{"workspace":"my-project","files":[{"path":"src/main.go","content":"package main\n"},{"path":"README.md","content":"Project notes\n"}]}}
```

`read` handles text/images, not directory listings; use Bash to list directories. `write` creates parents and overwrites files. `edit` validates unique, non-overlapping replacements against the original file before writing; legacy Pi edit forms remain accepted.

`batch_write` validates argument types, then attempts files in order with the same permission checks as `write`. `structuredContent` contains `written`, `failed`, and per-file `results`. Any failure sets `isError=true`; completed writes are **not rolled back**. Each file is replaced atomically, not the whole batch.

Bash runs at the workspace root. Omitting `timeout` sets no execution deadline; approval waiting has a separate two-minute limit. Pi text output uses a 2,000-line / 50 KiB display limit: read retains the head and Bash the tail. Bash may save full output under `.pi-output`. Images use MCP attachments, edit diffs are in `_meta.details`, and Bash timing/exit status are in `structuredContent`. See [Pi compatibility](docs/pi-compatibility.md).

Other Streamable HTTP clients can use `/mcp` with `Authorization: Bearer <YOUR_BEARER_TOKEN>`.

## Permissions and authentication

**Git Bash is not a sandbox.** Commands have the current OS user's permissions and may access files outside the workspace or use the network. Use Always allow only for trusted callers. File tools use Go `os.Root` and reject path escapes, unsafe device/file-stream paths, and unsafe symlink targets. Hard links or mounts created outside the app are not isolated by this policy.

The MCP request limit is 3 MiB. Image processing has additional input/pixel limits. Full output and error details can contain sensitive data. Known credential patterns are redacted from activity summaries, but not every sensitive value can be detected.

Current metadata sets `destructiveHint=false` for `write`, `edit`, `batch_write`, and `bash`, keeping `readOnlyHint=false`. These tools still modify or overwrite files; the hint does not make them additive or safe, and does not guarantee that Gemini skips confirmation.

OAuth state is sealed with AES-256-GCM in `oauth-state.json`; access/refresh tokens are stored as hashes. Changes are acknowledged only after atomic persistence succeeds. Storage errors appear in the dashboard. Normal updates/restarts preserve completed authorization; pending consent forms, one-use codes, and command approvals remain temporary.

Access tokens last one hour; refresh credentials last 30 days. Authenticated confidential clients reuse and extend the original refresh credential for [Google Persistent Linking](https://developers.google.com/connected-apps/mcp/oauth). Public clients without a secret retain single-use refresh rotation. Explicit revocation, credential rotation, and public URL changes still invalidate authorization.

## Activity and connection diagnosis

The latest 200 calls across all workspaces are stored in `audit.json` and restored after restarts. The dashboard groups/filters by workspace and shows failure details. Older missing error details cannot be reconstructed.

`GET /api/diagnostics` on the **admin port**, with the admin key, provides bounded request metadata and aggregate OAuth status. It records no raw URLs, query strings, headers, arguments, command/file contents, or credentials. Diagnostic request history is memory-only. If a conversation stalls while a fresh one works, inspect these records before restarting or changing authorization.

## Build and test

```bash
bash scripts/build.sh
bash scripts/test.sh http
```

Builds produce Windows/Linux executables in `dist/`. Run the group relevant to your change; browser tests are opt-in. DOM tests require Node.js and jsdom only during development. See [Testing](docs/testing.md), [Architecture](docs/design.md), and [Security](SECURITY.md).

## License

[MIT](LICENSE). Pinned Pi reference sources retain their original [MIT license](third_party/pi/LICENSE) and checksum manifest. Runtime credentials, logs, internal development notes, and private environment files are not included.
