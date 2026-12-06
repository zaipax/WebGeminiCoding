# Architecture

A single Go executable embeds the local dashboard and uses the official MCP Go SDK's Streamable HTTP transport.

- Port 8765 serves MCP, OAuth discovery, registration, consent, token exchange, and revocation.
- Port 8766 serves the dashboard/admin API with a separate key and direct loopback access. Forwarded requests and untrusted Host/Origin values are rejected.
- File tools open named workspaces through `os.Root`. Writes use atomic per-file replacement. Bash retains OS-user permissions and is not isolated by the file-tool root.
- Workspaces independently select `disabled`, `approve`, or `allow` for Bash. Approvals expire and are invalidated when relevant settings change.
- OAuth uses authorization codes, PKCE S256, one-use consent flows, trusted callbacks, access tokens, and authenticated refresh. Confidential clients use stable refresh credentials for Google Persistent Linking; public clients rotate refresh credentials.
- Encrypted snapshots are bound to connection identity/public URL. A durable revocation generation prevents stale snapshots from restoring revoked sessions. Persistence failure is never reported as a successful authorization change.
- Consent returns through a one-use same-origin ticket before navigating to the validated callback. OAuth pages keep scripts disabled by CSP. Their language links use server rendering and a language-only cookie.
- The dashboard shares an English/Chinese translation catalog with the server. User-controlled names, paths, commands, secrets, and logs are not globally replaced. Language changes do not write server settings.
- Activity history stores bounded, redacted summaries privately. Request diagnostics store only bounded metadata in memory, available through the admin listener.
- Tunnel management generates ngrok YAML/frpc TOML and manages only child processes started by the app. It does not configure remote infrastructure or issue TLS certificates.

The interface retains a blue-gray settings layout, keyboard focus outlines, and language selectors on the login screen and dashboard. Narrow screens use top navigation, wrapping controls, and an independently scrolling activity table.
