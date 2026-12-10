# MCP client compatibility for `perekat mcp`

Status: research note, December 2026. Read-only research; no code was changed.

Scope: `perekat mcp` over stdio, exposing Perekat devices as MCP tools. This note
covers which clients can load it, how they are configured, which protocol era
they speak, which optional features they implement, and what to test first.

Method: official docs were fetched in December 2026 (MCP specification, Claude
Code, Claude Desktop/MCP quickstart, OpenCode, Cursor/Grok Build, Zed, VS Code
Copilot, JetBrains, Codex, Devin/Windsurf). Where a client's docs do not state
something, the table says **not documented** instead of guessing. Third-party
sources are marked as such.

---

## 1. Protocol baseline

The current MCP revision is **2026-07-28**
([specification](https://modelcontextprotocol.io/specification/2026-07-28/index.md),
[changelog](https://modelcontextprotocol.io/specification/2026-07-28/changelog.md)).
It is a major break from the `initialize`-based era:

- Stateless: no `initialize`/`notifications/initialized`, no protocol-level
  sessions, no `Mcp-Session-Id`. Every request carries protocol version and
  client capabilities in `_meta`.
- `server/discover` is mandatory for modern servers; clients may probe it before
  anything else, including over stdio.
- Multi Round-Trip Requests (MRTR): server-initiated requests (`elicitation/create`,
  `roots/list`, `sampling/createMessage`) are replaced by an `InputRequiredResult`
  (`resultType: "input_required"`, `inputRequests`, optional `requestState`) that
  the client answers by retrying the original request with `inputResponses`.
- Every result carries `resultType` (`"complete"` or `"input_required"`).
- Roots, sampling and logging are **deprecated** in this revision.

The previous revision, **2025-11-25**, is still what many clients implement.
A server that wants wide compatibility must speak both eras: modern clients probe
with `server/discover`, legacy clients do `initialize`.

### stdio rules that matter for a Go server

From the [stdio transport spec](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/stdio.md):

- One JSON-RPC message per line on stdout, newline-delimited, **no embedded
  newlines**. Never pretty-print JSON.
- The server **MUST NOT** write anything to stdout that is not an MCP message.
  All logs (including debug/info) go to **stderr**; clients may capture, forward
  or ignore stderr.
- Shutdown: clients close stdin and expect the server to exit. Servers should
  exit promptly on stdin EOF; this is the only portable shutdown signal.
- If the server process exits unexpectedly, clients should restart it, and
  in-flight requests are lost because the protocol is stateless.

---

## 2. Client matrix

### 2.1 Transports and configuration

All clients below support **stdio** for local servers. "Streamable HTTP" is the
modern remote transport; SSE is the legacy remote transport. Perekat's MVP only
needs stdio, so the config column shows the stdio entry.

| Client | Transports | Where the stdio config lives | Minimal entry |
| --- | --- | --- | --- |
| **Claude Desktop** | stdio (local); remote via claude.ai connectors | macOS `~/Library/Application Support/Claude/claude_desktop_config.json`; Windows `%APPDATA%\Claude\claude_desktop_config.json`; Linux `~/.config/Claude/claude_desktop_config.json` | `{"mcpServers":{"perekat":{"command":"/path/perekat","args":["mcp"]}}}` |
| **Claude Code** | stdio, Streamable HTTP, SSE (deprecated), WebSocket | Project `.mcp.json`; user/local `~/.claude.json`; `claude mcp add` | `claude mcp add perekat -- /path/perekat mcp` |
| **OpenCode** | stdio (local), Streamable HTTP (remote) | `opencode.jsonc` in project; global `~/.config/opencode/opencode.json(c)`; `opencode mcp add` | `{"mcp":{"servers":{"perekat":{"type":"local","command":["/path/perekat","mcp"]}}}}` |
| **Cursor → Grok Build** | stdio, SSE, Streamable HTTP | `~/.cursor/mcp.json` (global) or `<workspace>/.cursor/mcp.json`; TUI uses `[mcp_servers]` in `config.toml` | `{"mcpServers":{"perekat":{"type":"stdio","command":"/path/perekat","args":["mcp"]}}}` |
| **Zed** | stdio, remote URL | `settings.json` under `context_servers`; open with `zed: open settings file` | `{"context_servers":{"perekat":{"command":"/path/perekat","args":["mcp"],"env":{}}}}` |
| **VS Code (Copilot agent)** | stdio, Streamable HTTP, legacy SSE | Copilot user config `$COPILOT_HOME/mcp-config.json` or `~/.copilot/mcp-config.json`; workspace `.mcp.json`; legacy editor-managed `.vscode/mcp.json` | `{"mcpServers":{"perekat":{"type":"stdio","command":"/path/perekat","args":["mcp"],"tools":["*"]}}}` |
| **Windsurf → Devin** | stdio, Streamable HTTP, SSE | `.devin/mcp_config.json` (project), `.devin/mcp_config.local.json`, `~/.config/devin/mcp_config.json` (Windows `%APPDATA%\devin\mcp_config.json`); legacy Windsurf path `~/.codeium/windsurf/mcp_config.json` | `{"mcpServers":{"perekat":{"command":"/path/perekat","args":["mcp"]}}}` |
| **JetBrains AI Assistant** | stdio, Streamable HTTP, SSE | IDE Settings → Tools → AI Assistant → MCP; JSON snippet, global or per-project. No file path documented. | `{"mcpServers":{"perekat":{"command":"/path/perekat","args":["mcp"]}}}` |
| **Codex / ChatGPT desktop / Codex CLI** | stdio, Streamable HTTP | `~/.codex/config.toml`, or `.codex/config.toml` in a trusted project | `[mcp_servers.perekat]`<br>`command = "/path/perekat"`<br>`args = ["mcp"]` |

Sources: Claude Desktop paths and JSON shape from
[modelcontextprotocol.io connect-local-servers](https://modelcontextprotocol.io/docs/2026-07-28/develop/connect-local-servers.md);
Claude Code from [code.claude.com/docs/en/mcp](https://code.claude.com/docs/en/mcp);
OpenCode from [opencode.ai/docs/mcp-servers](https://opencode.ai/docs/mcp-servers/) and
[opencode.ai/docs/config](https://opencode.ai/docs/config/);
Cursor/Grok Build from [cursor.com/docs/context/mcp](https://cursor.com/docs/context/mcp)
(the product was renamed Grok Build on 30 November 2026 after the SpaceX/Cursor deal,
see [coverage](https://thenextweb.com/news/grok-build-cursor-rename-spacexsi-agents-window));
Zed from [zed.dev/docs/ai/mcp](https://zed.dev/docs/ai/mcp);
VS Code from [MCP configuration reference](https://code.visualstudio.com/docs/agents/reference/mcp-configuration);
Windsurf/Devin from [docs.devin.ai MCP configuration](https://docs.devin.ai/cli/extensibility/mcp/configuration.md)
and the VS Code discovery table (legacy Windsurf path);
JetBrains from [jetbrains.com/help/ai-assistant/mcp](https://www.jetbrains.com/help/ai-assistant/mcp.html);
Codex from [developers.openai.com/codex/mcp](https://developers.openai.com/codex/mcp).

OS-specific notes:

- **Claude Desktop** is the only client whose per-OS config paths are documented by the MCP project itself
  ([connect-local-servers](https://modelcontextprotocol.io/docs/2026-07-28/develop/connect-local-servers.md)).
- **VS Code / Copilot** documents the Windows Claude Desktop path in its discovery table; its own
  user config uses `$COPILOT_HOME`, so it is OS-independent once that variable is set.
- **Devin** documents `%APPDATA%\devin\mcp_config.json` for Windows.
- **Zed** OS paths (`~/.config/zed/settings.json` on Linux/macOS, `%APPDATA%\Zed\settings.json` on Windows)
  are not in the page fetched; they come from the Zed docs' `zed: open settings file` action and
  third-party guides ([example](https://ai-powered.com/clients/zed)). Treat them as likely, not official.
- **OpenCode** documents `~/.config/opencode` as the global user directory; on Windows the system-wide
  directory is `%ProgramData%\opencode`. A Windows per-user path is not spelled out.

### 2.2 Feature support

Legend: ✔ supported and documented, ✖ explicitly not supported, ? not documented
on the pages reviewed, – not applicable.

| Client | Tools | Prompts | Resources | Elicitation | Sampling |
| --- | :-: | :-: | :-: | :-: | :-: |
| Claude Desktop | ✔ | ? | ? | ✔ (GA; see quirks) | ? |
| Claude Code | ✔ | ✔ | ✔ | ✔ (form + URL) | ? |
| OpenCode | ✔ | ✔ (as commands) | ✔ (via built-in tools) | ✔ | ? |
| Cursor → Grok Build | ✔ | ✔ | ✔ | ✔ | ? |
| Zed | ✔ | ✔ | ✖ | ✖ | ✖ |
| VS Code Copilot | ✔ | ✖ (not exposed in Copilot sessions) | partial (MCP Apps only) | ✔ | ✔ (deprecated) |
| Windsurf → Devin | ✔ | ✔ (slash commands) | ? | ? | ? |
| JetBrains AI Assistant | ✔ | ? (tools can be invoked with `/`; prompts not documented) | ? | ? | ? |
| Codex | ✔ | ? | ? | ? | ? |

Sources: Zed's
[supported features](https://zed.dev/docs/ai/mcp) explicitly say "Tools and Prompts" and invite
contributions for "Discovery, Sampling, Elicitation"; VS Code's
[MCP support table](https://code.visualstudio.com/api/extension-guides/ai/mcp) lists tools, sampling,
elicitation, MCP Apps, resources (for apps), roots (deprecated) and says prompts are not exposed in
Copilot sessions; OpenCode's [MCP docs](https://opencode.ai/docs/mcp-servers/) document elicitation,
resource tools and prompts-as-commands; Claude Code's
[MCP docs](https://code.claude.com/docs/en/mcp) document resources, prompts and both elicitation modes;
Grok Build's [MCP page](https://cursor.com/docs/context/mcp) lists tools, prompts, resources, roots,
elicitation and Apps; Devin documents prompts as slash commands in its
[MCP configuration](https://docs.devin.ai/cli/extensibility/mcp/configuration.md).
Claude Desktop elicitation GA is from the [Claude changelog](https://claude.com/changelog/mcp-elicitation).

### 2.3 Protocol revisions spoken

The MCP project does not publish a per-client revision matrix, and most vendors do
not state a revision. What is documented:

| Client | Documented revision behavior |
| --- | --- |
| Claude Code | v2 MCP runtime supports **2026-07-28** (adds it on top of the v1 runtime); v1 runtime speaks earlier revisions. It probes stdio servers for the new revision by default and can be pinned with `MCP_PROTOCOL_NEGOTIATION=legacy`. |
| OpenCode | `protocol: auto` (default) probes `server/discover` for **2026-07-28** and falls back to legacy; `legacy` speaks up to **2025-11-25**; `2026-07-28` requires the modern revision. |
| Zed | Feature docs link the **2025-11-25** specification; the exact negotiated revision is not stated. |
| VS Code Copilot | Docs cite the **2026-07-28** spec and the SDK v2 protocol guidance; per-connection negotiation is not stated. |
| Cursor → Grok Build, Claude Desktop, Codex, JetBrains, Devin/Windsurf | Not documented. Assume mixed generations; test both a legacy handshake and a modern probe. |

Sources: Claude Code [MCP client runtimes](https://code.claude.com/docs/en/mcp);
OpenCode [protocol version](https://opencode.ai/docs/mcp-servers/#protocol-version);
Zed [MCP docs](https://zed.dev/docs/ai/mcp); VS Code [MCP integration reference](https://code.visualstudio.com/api/extension-guides/ai/mcp).

---

## 3. Known quirks

### stdout and logging

- Any stray stdout byte (a `log.Printf`, a banner, a Go panic trace written to stdout,
  a progress bar) can corrupt the JSON-RPC stream. Route every log to stderr and
  keep stdout exclusively for newline-delimited MCP messages
  ([stdio spec](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/stdio.md)).
- On Windows, a console window or child process inheriting the handle can also
  pollute stdio; launch without a console window where possible.

### Environment passing

- Claude Code: `--env KEY=value`, and `${VAR}` expansion in `.mcp.json`.
- Codex: `env` table plus `env_vars` allowlist (plain names or `{name, source}`).
- OpenCode: `environment` is merged over the inherited environment; `{env:NAME}` substitution.
- Grok Build/Cursor: `env`, `envFile`, `${env:NAME}` interpolation.
- VS Code Copilot: `env` with `${NAME}` / `${NAME:-default}` references.
- Devin: `env`, `${env:VAR}`, `${file:/path}`.
- Zed: `env` object in the `context_servers` entry.
- JetBrains: the documented JSON snippet has only `command` and `args`; no env field is documented.
- Claude Desktop: `env` is documented (the Windows `%APPDATA%` workaround uses it).

Implication: `perekat mcp` must work with no required environment variables, and
must not depend on inheriting the user's full shell environment.

### Working directory

- Claude Code sets `CLAUDE_PROJECT_DIR` to the project root in the spawned server's environment,
  and warns that the working directory is not a reliable substitute.
- OpenCode has `cwd` (defaults to the workspace), Codex has `cwd`, VS Code has `cwd` in the Copilot
  user config form, and JetBrains has a working-directory field.
- Other clients do not document it.

Implication: never resolve Perekat state, binary paths or device paths against the
current directory. Use explicit configuration or the daemon's own state directory.

### Windows paths and quoting

- JSON on Windows needs escaped backslashes: `"C:\\Users\\me\\bin\\perekat.exe"`.
- Claude Desktop's own docs show an `ENOENT`/`${APPDATA}` failure mode that is fixed by adding an
  expanded `APPDATA` to the server's `env`
  ([connect-local-servers](https://modelcontextprotocol.io/docs/2026-07-28/develop/connect-local-servers.md)).
- `command` + `args` is an argv array, not a shell string in every client. Avoid relying on shell
  quoting; prefer an absolute executable path and separate args. The common `cmd /c npx` wrapper
  seen in older Windows setups is not documented by these clients in 2026 and should not be
  assumed.
- Perekat's Go build produces a single `.exe`, which sidesteps the usual Windows launcher problems
  (no `npx`/shebang).

### Timeouts

| Client | Startup | Tool call |
| --- | --- | --- |
| Codex | `startup_timeout_sec`, default **10 s** | `tool_timeout_sec`, default **60 s** |
| OpenCode | `startup`, default **30 s** | `execution`, default **12 h**; `catalog` 30 s |
| Claude Code | `MCP_TIMEOUT` (example 10 s); no default stated | `MCP_TOOL_TIMEOUT` (unset ≈ 28 h); idle limit 30 min on stdio, 5 min on HTTP; per-server `timeout` |
| VS Code, Zed, JetBrains, Claude Desktop, Devin, Grok Build | not documented on the pages reviewed | not documented |

A tool that blocks on a dead daemon will therefore fail after ~10 s in Codex but may hang far
longer elsewhere. Dial the daemon with a short timeout and return a tool error promptly.

### Large tool results

- **Claude Code**: warning at 10k tokens; default cap 25k tokens (`MAX_MCP_OUTPUT_TOKENS`);
  successful text results over 50,000 characters are persisted to a file and replaced with a
  file reference; a tool can set `_meta["anthropic/maxResultSizeChars"]` up to 500,000;
  error text over ~11k characters keeps the first 5k and last 5k; HTTP/SSE responses over 16 MiB
  are cut off and fail.
- **OpenCode**: `tool_output.max_lines` (2000) and `max_bytes` (51200) by default.
- **Codex**: per-tool `output_token_limit`, otherwise the model's truncation budget.
- **VS Code, Zed, JetBrains, Claude Desktop, Devin, Grok Build**: not documented on the pages reviewed.

Design consequence: return bounded results (a `maxBytes` argument, truncation marker, total size)
and let the model ask for the next slice. Do not rely on the client to cut a 20 MB file.

### Tool annotations and confirmation UX

- **Claude Code**: `readOnlyHint` makes calls parallelizable and repeat-safe; `idempotentHint` allows
  a retry after a dropped connection; `anthropic/requiresUserInteraction` suppresses one-tap approval.
  Approval is a normal permission prompt (`/permissions`).
- **Codex**: `default_tools_approval_mode` can be `auto`, `prompt`, `writes` or `approve`; in `writes`
  mode it prompts for tools that are not marked read-only. Per-tool `tools.<tool>.approval_mode`.
- **VS Code Copilot**: tool approval depends on session permissions and policy; the docs explicitly
  say `readOnlyHint` is not a permission grant and does not bypass approval.
- **Zed**: `agent.tool_permissions.default` = `confirm` (default), `allow`, `deny`; per-tool keys are
  `mcp:<server>:<tool>`.
- **OpenCode**: ordered permission rules (`allow` / `ask` / `deny`) matched on `<server>_<tool>`.
- **Devin**: prompts by default; `permissions.allow` / `deny` / `ask` can match `mcp__server__tool`.
- **Grok Build/Cursor**: asks for approval before MCP tools by default; run modes can classify them.
- **Claude Desktop**: shows an approval UI before file operations; annotation display is not documented.
- **JetBrains**: approval behavior for consumed MCP tools is not documented.

Recommendation: mark every read tool `readOnlyHint: true`, mark writes with
`destructiveHint`/`idempotentHint` honestly, and still enforce permission inside the Perekat
broker. Annotations are hints; a malicious or careless client can ignore them.

---

## 4. Recommendation for Perekat's MVP

### 4.1 Target clients first

1. **Claude Code** (stdio, both elicitation modes, resources, prompts, strict output limits,
   restarts stdio). It exercises the modern `2026-07-28` path and is the most demanding client.
2. **OpenCode** (stdio, protocol probe with legacy fallback, elicitation, pooled local processes).
   It exercises both protocol eras and is the harness this research runs in.
3. **Zed** (tools + prompts only, no elicitation, no resources). It is the best "minimal client"
   baseline: if the server works in Zed, it does not depend on optional features.

Add **Cursor → Grok Build** next (large GUI audience, elicitation + resources + prompts), but do not
block the MVP on it: its docs are mid-rebrand and it is harder to pin to a revision.

### 4.2 Minimal useful tool set

Keep exactly the read-only core already proposed in §7.2 of the platform spec
(`docs/superpowers/specs/2026-12-10-platform-expansion-design.md`):

| Tier | Tools | Why |
| --- | --- | --- |
| 0 (ship) | `devices_list` | Cheap, always useful, verifies the daemon link. |
| 0 (ship) | `fs_read` (`device`, `path`, `maxBytes`) | The canonical "read a file from another device" action. |
| 0 (ship) | `clipboard_history` (`limit`) | Perekat's most distinctive local capability. |
| 1 (ship if easy) | `fs_list`, `fs_search` | Makes `fs_read` usable without guessing paths. |
| Defer | `clipboard_set`, `fs_write`, `send_text`, `send_files` | Write path needs the broker + elicitation fallback proven first. |
| Defer | resources, prompts, notifications, transfers | Each adds a client-specific surface; none is needed for the core story. |

Rules for all of them: absolute paths only, enforce broker roots regardless of client, return a
short structured text result (device, path, bytes, truncated flag), and never stream an unbounded
file into the model context.

### 4.3 Manual test matrix

Run each row in each target client. "Pass" means the client listed the tools, the call returned the
expected content or error, and no client hung or crashed.

| # | Scenario | Claude Code | OpenCode | Zed | Pass criteria |
| --- | --- | --- | --- | --- | --- |
| 1 | Daemon running, 2 paired devices, call `devices_list` | ☐ | ☐ | ☐ | Both devices returned; tool marked read-only; no approval prompt for a read. |
| 2 | Read a small text file on a paired device via `fs_read` | ☐ | ☐ | ☐ | Exact bytes, no path escape, result under the client's display limit. |
| 3 | `clipboard_history` with `limit: 5` | ☐ | ☐ | ☐ | At most 5 entries, newest first, no secrets from password managers. |
| 4 | Denied permission: path outside configured roots | ☐ | ☐ | ☐ | Immediate tool error ("denied"), no hang, one audit line with `decision=deny`. |
| 5 | Big file: 1 MB / ~200k characters via `fs_read` | ☐ | ☐ | ☐ | Truncated with a marker and total size; Claude Code may persist to a file; no client crash or 16 MiB failure. |
| 6 | Daemon down (socket removed), call any tool | ☐ | ☐ | ☐ | Prompt tool error "daemon is not running"; no 10 s/30 s/120 s hang. |
| 7 | Daemon restart while MCP process stays alive | ☐ | ☐ | ☐ | Next tool call reconnects (or fails once with a clear error), then succeeds; no stale-socket lockup. |
| 8 | Elicitation path (optional): `fs_write` with `ask` | ☐ (form) | ☐ (form) | n/a (no elicitation) | Claude Code/OpenCode show a form; Zed falls back to the Perekat window; timeout denies. |
| 9 | stdout hygiene: run with `PEREKAT_DEBUG=1` | ☐ | ☐ | ☐ | Debug logs appear only on stderr; protocol stays valid. |
| 10 | Windows: config path with spaces | ☐ | ☐ | ☐ | Server starts with an absolute quoted argv; no `${APPDATA}`/ENOENT failure. |

Rows 1-6 are the release gate. Rows 7-10 are required before calling Windows supported.

---

## 5. Risks

1. **Elicitation is not universal.** Zed explicitly does not implement it; Codex, JetBrains,
   Devin and Claude Desktop do not document it. Claude Desktop has open reports of declaring the
   capability but never rendering the form
   ([example](https://github.com/anthropics/claude-code/issues/105334),
   [another](https://github.com/anthropics/claude-code/issues/96043)), which can hang a call until
   the client timeout. Mitigation: keep the Perekat confirmation window as the mandatory fallback
   (already in the platform spec), cap the wait at 120 s, deny on timeout, and never make a tool
   depend on elicitation to complete.
2. **Resource auto-discovery.** Claude Code automatically provides list/read resource tools when a
   server advertises resources; OpenCode ships `list_mcp_resources` / `read_mcp_resource`. Exposing a
   device filesystem as MCP resources invites the model to enumerate it and burn context.
   Mitigation: no resources in the MVP; if added, make them opt-in, small and per device.
3. **Stdio process outlives the daemon.** The MCP process is a child of the client, not of the
   daemon. Clients restart it on crash (spec), Codex lazily starts it, Claude Code may restart it on
   the next tool call, and OpenCode can pool one local server across directories. A cached IPC
   connection will point at a dead socket after a daemon restart. Mitigation: dial per request or
   reconnect on error; never tie state to cwd or to process lifetime; exit cleanly on stdin EOF.
4. **Protocol era split.** Modern clients (`2026-07-28`) are stateless and use MRTR; legacy clients
   (`2025-11-25` and older) use `initialize`. Getting this wrong shows up as "server starts but no
   tools". Mitigation: rely on the SDK's negotiation, test one modern client (Claude Code/OpenCode)
   and one legacy-ish client (Zed) explicitly, and never emit non-MCP bytes while probing.
5. **Output size.** Claude Code persists >50k characters to a file, OpenCode caps at 51,200 bytes,
   Codex truncates by tokens, and other clients are undocumented. A single huge `fs_read` can look
   like a failure. Mitigation: `maxBytes`, pagination and an explicit truncation marker.
6. **Permission model mismatch.** Clients disagree on whether annotations bypass approval (VS Code:
   no; Codex: read-only influences `writes` mode; Claude Code: read-only enables parallelism). Never
   treat a client approval as sufficient: the Perekat broker must enforce roots and device policy.
7. **Windows.** Only Claude Desktop paths and a few client configs are documented per OS; Perekat's
   Windows build is still unverified on real hardware (README limitation). Path escaping, console
   windows and process-tree shutdown (Claude Code closes stdin then kills the tree after 300 ms)
   need real-machine testing.
8. **Rebrand churn.** Cursor is now Grok Build, Windsurf is now Devin. Config paths and product
   names in guides will lag or conflict. Prefer the current official docs and keep the server
   client-agnostic: stdio + `mcpServers`-style JSON covers nearly everyone.

---

## 6. Sources

- MCP specification 2026-07-28: <https://modelcontextprotocol.io/specification/2026-07-28/index.md>
- MCP changelog 2026-07-28: <https://modelcontextprotocol.io/specification/2026-07-28/changelog.md>
- MCP stdio transport: <https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/stdio.md>
- MCP client concepts (elicitation/MRTR): <https://modelcontextprotocol.io/docs/2026-07-28/learn/client-concepts.md>
- MCP extension support matrix: <https://modelcontextprotocol.io/extensions/client-matrix.md>
- Claude Desktop local server setup: <https://modelcontextprotocol.io/docs/2026-07-28/develop/connect-local-servers.md>
- Claude Code MCP: <https://code.claude.com/docs/en/mcp>
- Claude elicitation GA: <https://claude.com/changelog/mcp-elicitation>
- OpenCode MCP: <https://opencode.ai/docs/mcp-servers/>
- OpenCode config: <https://opencode.ai/docs/config/>
- Cursor/Grok Build MCP: <https://cursor.com/docs/context/mcp>
- Zed MCP: <https://zed.dev/docs/ai/mcp>
- VS Code MCP configuration: <https://code.visualstudio.com/docs/agents/reference/mcp-configuration>
- VS Code MCP integration reference: <https://code.visualstudio.com/api/extension-guides/ai/mcp>
- JetBrains AI Assistant MCP: <https://www.jetbrains.com/help/ai-assistant/mcp.html>
- Codex MCP: <https://developers.openai.com/codex/mcp>
- Devin/Windsurf MCP configuration: <https://docs.devin.ai/cli/extensibility/mcp/configuration.md>
- Perekat platform spec §7: `docs/superpowers/specs/2026-12-10-platform-expansion-design.md`
