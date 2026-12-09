# WebGeminiCoding

[English](README.md) | 简体中文

让 Gemini 网页版通过 MCP 连接本机项目目录。Go 实现，中英文管理页内置在同一个程序中，不需要安装 Node.js。

## 已有功能

- `read`：读取文本或图片，支持按行分段读取。
- `write`：创建／覆盖文件，自动创建父目录。
- `batch_write`：一次创建／覆盖多个文件，逐个返回成功或失败。
- `edit`：一次替换一处或多处文字；所有替换基于同一份原文检查，失败时不修改文件。
- `bash`：Windows 使用 Git Bash，每个工作区可选禁止、每次询问、始终允许。
- 每个目录独立设置读、写、命令权限，配置保存后立即生效。
- Bearer 密钥，以及 OAuth 授权码、PKCE、动态客户端注册、刷新与撤销。
- OAuth 授权加密保存，更新／重启后继续使用；保存异常在管理页明确提示。
- 生成 ngrok v3 YAML 和 frpc TOML，启动／停止本程序创建的隧道进程。
- 最近 200 条调用记录，按工作区分组／筛选，失败时显示隐藏已知凭据的错误摘要。

## 本机启动

### Windows 一键启动（自动配置 ngrok）

双击项目根目录的 `start.cmd`。脚本会依次完成：

1. 检查项目程序；程序缺失或源码更新时，使用已安装的 Go 自动构建。
2. 复用已配置的 ngrok、本程序已下载的 ngrok 或 PATH 中的 ngrok；没有时，从 [ngrok 官网](https://ngrok.com/download/windows)下载并解压。
3. 启动 ngrok，转发本机 MCP 端口，获取实际 HTTPS 地址并保存到“连接设置”。已配置 ngrok 域名时继续使用该域名。
4. 自动启动项目。打开 <http://127.0.0.1:8766>，使用窗口显示的管理密钥登录。Gemini 连接地址是窗口中的公网地址加 `/mcp`。

第一次没有保存 ngrok Authtoken 时，脚本会提示输入，输入内容不显示；可从 [ngrok 控制台](https://dashboard.ngrok.com/get-started/your-authtoken)复制。之后自动使用已保存的密钥，也支持 `NGROK_AUTHTOKEN` 环境变量。下载的程序保存在私有配置目录的 `bin/ngrok.exe`，不会写入代码仓库。

保持启动窗口打开，按 **Ctrl+C** 退出，项目和本次启动的 ngrok 会一起停止。管理页也可停止／重新启动隧道。启动失败时会显示原因，不会把未成功获取的域名写入配置。重复启动不会关闭已有进程；请先退出原来的项目窗口。已有开放目录、权限和连接密钥会保留；公网域名变化时，Gemini 需要重新连接授权。

源码构建需要 Go 1.26.3 或更新版本；已有支持 `-ngrok` 的程序时可直接使用。可执行 `start.cmd -DataDirectory C:/private/WebGeminiCoding` 使用其他配置目录。命令行也可运行 `webgemini.exe -ngrok`；首次使用需先设置 Authtoken 环境变量或通过脚本输入。

### 手动启动

已经构建时，直接运行 `dist/webgemini.exe`，保持启动窗口打开。默认不开放任何目录、不启动公网隧道。

从源码运行，需要 Go 1.26.3 或更新版本。在 **Git Bash** 中执行：

```bash
go run ./cmd/webgemini
```

管理页会跟随浏览器语言，可在登录页或页面顶部选择 English / 简体中文。语言偏好保存在当前浏览器，切换时保留未保存的设置。OAuth 授权页也提供语言切换。

然后打开 <http://127.0.0.1:8766>，输入启动窗口中的“管理密钥”。此密钥与给客户端使用的连接密钥相互独立。

1. 在“开放目录”添加项目的绝对路径，例如 `C:/Projects/my-project`，名称填 `my-project`。
2. 选择读取、写入权限，并设置 Bash 权限：禁止、每次询问、始终允许。允许 Bash 的两档都需要同时允许读取、写入。
3. 点击“保存目录设置”立即生效，无需重启。每次询问模式下，命令会显示在管理页上方，由你允许或拒绝；始终允许模式直接执行。

| Bash 权限 | 配置值 | 行为 |
| --- | --- | --- |
| 禁止 | disabled | 拒绝执行，不弹确认 |
| 每次询问 | approve | 每条命令先在本机确认 |
| 始终允许 | allow | 直接执行，不逐条确认 |

各工作区互相独立，新目录默认禁止，已有设置不自动改变。保存工作区配置变更时，受影响的旧待确认命令失效，需要重新发起；已启动命令不会因切换档位自动中断。这里设置的是本机 MCP 权限，Gemini 自身的操作确认是另一层控制。

默认管理端口 `8766`，MCP 端口 `8765`，都只监听 `127.0.0.1`。请使用上述 IP 地址访问；默认不接受 `localhost` 这个 Host。

“调用记录”默认按工作区分组，也可选择单个工作区。每组显示调用和失败数量，最新记录在前；历史中已经删除或未配置的工作区仍可查看。筛选在自动刷新时保留。失败行下方直接显示原因，常见原因提供中文说明；Bash 失败显示退出码和必要的 stderr 摘要，不复制 stdout 或完整输出到调用记录。摘要最多约 2 KiB，隐藏本程序已知密钥及常见凭据格式，但诊断仍可能包含文件路径等上下文。只有本机管理接口可读取这些记录。

所有工作区合计保留最近 200 条记录，自动保存到本机配置目录的 `audit.json`，更新和重启后继续显示，超过 200 条时删除最早的记录。以前已经从内存清空的记录无法恢复；旧记录没有保存的失败原因也无法补回。

保存失败时，调用记录页面会明确提示“目前仅存在内存中”；恢复写入后会连同暂存记录一并保存。若 `audit.json` 损坏或格式不支持，程序保留原文件并显示提示，不用空记录覆盖它；修复或移开该文件后重启再读取。文件位于私有配置目录，仍只通过本机管理接口查看。

Windows 默认配置目录：`%APPDATA%/WebGeminiCoding`，内含 `config.json`、`secrets.json` 和调用记录 `audit.json`。可以用 `webgemini.exe -data C:/private/WebGeminiCoding` 指定其他目录。配置目录及其父目录不能作为开放工作区。

## 通过 ngrok 连接 Gemini

1. 自行安装 ngrok，在其控制台取得 Authtoken 和分配的 HTTPS 域名。
2. 在管理页“连接设置”填入根地址，例如 `https://example.ngrok.app`，保存。
3. 在“公网隧道”选择 ngrok，填写本机 `ngrok.exe` 路径和 Authtoken，保存后启动隧道。也可以下载配置，手动执行 `ngrok start --all --config ngrok.yml`。
4. 在 Gemini 网页版的 Settings → Connected Apps 中添加管理页显示的 `https://example.ngrok.app/mcp`。
5. OAuth 登录页要求“连接确认密钥”。在本机管理页“连接设置 → 显示凭据”中查看，只填入本程序的授权页，不要发送到 Gemini 对话。
6. 如果客户端不使用动态注册，在 Gemini 的高级选项填写管理页显示的 OAuth Client ID 与 Client Secret。

点击“允许连接”后，会短暂显示“正在返回连接页面”，再自动回到 Gemini。如果浏览器阻止自动导航，可点击返回页中的“继续返回 Gemini 或客户端”。

Google 官方目前对自定义应用有账号、地区、语言等限制。如果账号看不到自定义应用入口，单独运行 MCP 不能解除该限制。详见 [Gemini 自定义应用说明](https://support.google.com/gemini/answer/17209137) 和 [OAuth 接入说明](https://developers.google.com/connected-apps/mcp/oauth)。

ngrok 免费入口可能为浏览器类型的 GET 请求返回提示页，而不是 API 的 JSON。客户端可添加 ngrok-skip-browser-warning 请求头；MCP 服务无法替客户端在入口拦截前添加这个头。客户端不能设置该请求头时，应使用没有提示页的入口。参见 [ngrok 官方说明](https://ngrok.com/docs/pricing-limits/free-plan-limits#removing-the-interstitial-page)。

已使用 ngrok 实际公网地址验证基础连通、鉴权与五个工具的发现（含 batch_write）。Gemini 端的实际授权与确认行为仍需在客户端验证。隧道“进程运行中”不等于公网已经连通，请同时检查日志。

## 使用 frp

1. 自行准备已有 frps 服务器，将域名解析到服务器。服务器需开启 `vhostHTTPSPort = 443`；客户端连接端口默认 `7000`。
2. 准备域名对应的 HTTPS 证书和私钥，保存在运行本程序的电脑上。
3. “连接设置”填入 `https://你的域名`。“公网隧道”选择 frp，填写 `frpc.exe` 路径、服务器地址、连接端口、Token、证书与私钥的本机绝对路径。
4. 保存后启动。生成的配置使用 frpc `https2http` 插件，将 HTTPS 转到 `127.0.0.1:8765`。也可下载配置后运行 `frpc -c frpc.toml`。

程序只管理自己的 ngrok／frpc 子进程；手动模式需自行安装隧道软件，一键启动可自动下载 Windows 版 ngrok。不修改服务器配置、不申请证书。参考 [frp HTTPS 配置](https://gofrp.org/en/docs/examples/https2http/) 和 [ngrok v3 配置](https://ngrok.com/docs/gateway/agent/config/v3)。

## 其他 MCP 客户端

使用 Streamable HTTP 地址 `/mcp`，请求头为：

```text
Authorization: Bearer <管理页中的 Bearer 密钥>
```

所有工具都需要 `workspace`。原有四个工具的其余调用参数按固定的 Pi 版本对齐，额外提供 `batch_write`。文件路径支持相对路径，也支持所选工作区内的绝对路径：

```json
{"name":"read","arguments":{"workspace":"my-project","path":"src/main.go","offset":1,"limit":100}}
```

| 工具 | 参数（除 workspace） |
| --- | --- |
| read | path、可选 offset、limit |
| write | path、content |
| batch_write | files 数组，每项为 path、content，1～100 个文件 |
| edit | path、edits 数组，每项为 oldText、newText |
| bash | command、可选 timeout（秒） |

`read` 用于文件，不再列出目录；列出目录请使用 `bash` 的 `ls` 等命令，按该工作区的 Bash 权限执行。Bash 在所选工作区根目录运行，需要进入子目录可写 `cd 子目录 && 命令`。`edit` 同时兼容 Pi 保留的旧式 oldText/newText 输入，但新工具定义使用 edits 数组。服务初始化说明和每个工具的 workspace 参数都会提示当前可用名称。客户端缓存工具定义时，需要重新连接或刷新工具。

图片返回 MCP 图片附件。读取和 Bash 超长输出使用 Pi 的 2000 行／50 KiB 截断规则；读取保留开头，Bash 保留末尾。编辑返回的 diff、patch 等详情位于 MCP `_meta.details`，Bash 的退出码、用时和完整输出信息位于 `structuredContent`。完整对照版本、结果映射和保留的权限边界见 [Pi 对齐说明](docs/pi-compatibility.md)。

批量写入示例：

```json
{"name":"batch_write","arguments":{"workspace":"my-project","files":[{"path":"src/main.go","content":"package main\n"},{"path":"README.md","content":"项目说明\n"}]}}
```

`batch_write` 先检查整批参数类型，再按顺序调用与 `write` 相同的写入检查；部分文件失败时继续尝试后面的文件，取消后不再尝试余项。结果的 `structuredContent` 包含 `written`、`failed` 和逐文件 `results`（path、success、可选 error），任一失败会设置 `isError=true`。成功文件不会回滚；每个文件分别原子替换，整批不是事务。整批请求仍受 3 MiB 请求体限制，并记录为工作区的一条调用记录。

当前版本中，`write`、`edit`、`batch_write`、`bash` 显式上报 `destructiveHint=false`，仍保留 `readOnlyHint=false`。这是客户端提示设置，不改变工具覆盖／修改文件或执行命令的能力，也不代表只做新增；文件工具的目录与写权限检查仍执行，Bash 继续按工作区三档权限执行。Bash 保留 `openWorldHint=true`、`idempotentHint=false`，命令可以访问网络且重复执行可能产生不同效果。Gemini 是否弹出确认由客户端决定，不能保证免确认。

## 权限边界

文件工具通过 Go `os.Root` 限制目录内访问，拒绝路径越界、Windows 设备／文件流路径以及目录外的软链接；绝对路径也必须位于所选工作区内。写入通过临时文件原子替换。工作区不能互相包含，避免宽权限覆盖窄权限。

**Git Bash 不是沙箱。** 获准命令拥有当前 Windows 用户的操作能力，可以访问目录之外的文件或网络，命令调用的脚本同样如此。“始终允许”会跳过逐条确认，仅用于你信任的工作区与调用方。文件权限也不能隔离用户事先建立的硬链接或挂载点。

命令与 Pi 一样，不传 timeout 时不设执行超时；传入时应是正数秒，支持小数。每次询问模式的等待确认另有 120 秒上限。旧版设置里的默认 60 秒上限已停用。Bash 继承服务进程环境，以便使用已有工具链和代理配置；获准的命令能够读取该用户环境与文件。

文本读取不再有旧版 2 MiB 文件上限，普通分段读取以有界内存扫描；单次 MCP 请求体仍有 3 MiB 的传输限制。图片超过默认尺寸／编码大小时会缩小，服务另外保留 64 MiB 输入和约 3200 万像素的资源保护。Bash 被截断的完整输出保存在该工作区的 `.pi-output` 中，可用 read 继续读取；该目录可能包含命令输出中的敏感内容。

MCP 公网端口不提供管理 API。管理页检查回环来源、Host、Origin 和独立密钥，拒绝常见代理转发头。不要把管理端口转发出去。程序没有对任意代理进行检测的能力。

OAuth 动态客户端注册、访问／刷新状态以 AES-256-GCM 加密保存在私有配置目录的 `oauth-state.json`，访问和刷新凭据只保留摘要，不存原文。程序启动时只读恢复，正常更新或重启不再清掉已完成的授权。密钥由现有连接凭据及内部撤销代次派生，不需要用户再管理一把密钥；状态还绑定公网地址和客户端身份。配置文件与下载的隧道文件仍含有凭据，请保持为私有文件；Windows 管理员和当前用户能够读取它们。

访问令牌有效期仍为一小时，刷新令牌有效期为 30 天。0.5.2 起，带客户端密钥的静态／动态客户端按 [Google Persistent Linking 要求](https://developers.google.com/connected-apps/mcp/oauth) 在续期时返回原刷新令牌，并延长其服务端期限，避免 Google 保留原凭据后续无法续期；客户端密钥仍须校验。默认动态注册使用 client_secret_basic，Gemini 高级设置中的静态客户端也属于此类。公开的无密钥客户端（none）继续保持刷新令牌轮换与单次使用保护。正常续期保留尚未过期的旧访问令牌到其原定失效时间，避免并发请求突然 401；显式撤销仍使同一授权的访问与刷新凭据全部失效，重启不能恢复已撤销凭据。客户端续期和撤销协议参见 [RFC 6749 §6](https://www.rfc-editor.org/rfc/rfc6749.html#section-6) 与 [RFC 7009](https://www.rfc-editor.org/rfc/rfc7009.html)。

只有成功保存后才返回新的授权、客户端注册或续期结果；写入失败返回 503 并允许安全重试，管理页显示原因提示。文件损坏、被篡改或格式不支持时保留原文件、拒绝载入不可信授权，不静默覆盖；管理页提示检查文件，或由用户重新生成连接密钥后重新授权。显式撤销全部授权使用单独保存在私有凭据文件中的内部代次，防止会话快照写入失败后旧授权在重启时重新生效。公网地址改变或重新生成连接密钥也会主动使旧授权失效。

命令审批、尚未完成的授权页面与一次性授权码仍是临时状态，重启后需重新发起。0.4.x 旧版已经丢失的授权无法恢复，升级到 0.5.0 后需重新连接并完成一次授权；之后正常更新／重启保留已完成的连接。调用记录继续独立保存，不随重启清空。

连接卡住时，可用本机管理凭据访问管理端口的 `GET /api/diagnostics`。它提供最近 200 个已完成的公网接口请求和当前请求、耗时、HTTP 状态、MCP 方法／工具名称、认证结果、续期方式、应用层错误标记，以及有效访问／续期记录数量。只记录固定接口路径和可信操作名称，不保存查询串、请求头、密钥、请求／响应内容、命令、文件路径或文件内容。诊断只在内存保留，重启清空；该接口不在 MCP 公网端口开放。

0.5.1 对无效或过期 Bearer 凭据的 401 响应补充 `WWW-Authenticate` 的 `error="invalid_token"`，帮助客户端识别应续期后重试；未提供凭据时继续使用普通发现挑战。依据 [RFC 6750 §3](https://www.rfc-editor.org/rfc/rfc6750.html#section-3)；不能仅凭该改动断定 Gemini 某次转圈的原因。可配合 [Gemini Developer Mode 的 Event Log](https://developers.google.com/connected-apps/mcp/dev-mode/usage) 核对客户端实际请求。

## 构建和分组测试

在 Git Bash 中构建 Windows／Linux 单文件程序：

```bash
bash scripts/build.sh
```

测试分组：`config`、`filesystem`、`oauth`、`oauth-storage`、`tools`、`batch-write`、`http`、`tunnel`、`compatibility`、`audit`、`diagnostics`，可分别运行 `bash scripts/test.sh oauth-storage`。后续改动按相关分组测试。使用独立测试目录或限额容器执行相关分组；Windows 特有的 Git Bash、路径及原子保存／进程重启在 Windows 临时目录验证。参见 [测试说明](docs/testing.md)。中英文交互另有 `scripts/i18n-test.cjs`。

## 开源与许可

源码采用 [MIT 许可证](LICENSE)。Pi 参考源码保留其原始 [MIT 许可](third_party/pi/LICENSE) 和版本／校验清单。

公开仓库仅包含脱敏后的源码、合成测试数据和通用示例，不包含运行配置、授权状态、隧道凭据、日志或内部开发记录。报告问题前请移除密钥、真实目录和文件内容。
