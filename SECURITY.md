# Security

This server can modify local files and execute commands with the current user's permissions. Deploy it only for callers you trust.

- Keep the admin listener on loopback. Forward only the MCP/OAuth listener.
- Use HTTPS and keep connection and tunnel credentials private.
- Workspace checks for file tools do not sandbox Git Bash. Always allow skips individual local approvals.
- `destructiveHint=false` does not make write, edit, batch-write, or Bash safe or read-only.
- Exclude private config, credentials, OAuth state, audit history, logs, command output, tunnel configs, certificates, and keys from repositories and issue reports.
- Normal restarts preserve completed authorization, not pending consent or command approvals.

Do not post credentials, private file contents, or live authorization callbacks in public issues. Use GitHub's private vulnerability-reporting feature when available, or contact the maintainer through their GitHub profile to arrange a private report.

Review the entire reachable history and commit identities before publishing a fork. The publication checker in `scripts/` is a guardrail, not a substitute for review or a dedicated secret scanner.
