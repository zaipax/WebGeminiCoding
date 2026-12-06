# Pi compatibility

The base tools follow Pi commit [`0ae0abb12b3859164f626510537d14c495b26763`](https://github.com/earendil-works/pi/tree/0ae0abb12b3859164f626510537d14c495b26763/packages/coding-agent/src/core/tools), with a required `workspace` and local permission checks. `batch_write` is additional; the base schemas remain unchanged.

| Tool | Parameters besides workspace |
| --- | --- |
| read | path, optional offset/limit |
| write | path, content |
| edit | path, edits[] containing oldText/newText |
| bash | command, optional positive timeout in seconds |

Text reads retain the first 2,000 lines / 50 KiB with continuation hints. Bash display output retains the tail; full output is stored under the selected workspace. There is no default command execution deadline.

Edits match unique, non-overlapping regions of the original file and preserve Pi normalization, BOM/newline handling, and bounded diff output. Legacy edit inputs remain accepted without being advertised as the primary schema.

MCP content and `isError` carry visible results. Edit details are in `_meta.details`. Bash exposes its object through `structuredContent`; read values are wrapped in `structuredContent.result` because structured MCP output requires an object. Images also use standard MCP attachments. Go and Pi use different image encoders; encoded bytes are not guaranteed to match exactly.

Paths may be relative or absolute inside the chosen workspace. Windows supports common drive, Git Bash/MSYS, WSL-style, and file URL inputs while retaining root checks. Commands use Git Bash and Job Objects to terminate process trees; there is no PowerShell/WSL execution fallback.

Intentional boundaries include authentication, directory allowlists, permissions, a 3 MiB request limit, image resource limits, approval timeouts, and private runtime storage. A working directory does not isolate a Bash command from the rest of the user's filesystem.

The upstream reference files are unmodified. SHA-256 values and dependency versions are in `third_party/pi/reference.json`; the license remains in `third_party/pi/LICENSE`. Fixtures run pinned upstream tool logic with an isolated adapter, then are checked by Go tests.
