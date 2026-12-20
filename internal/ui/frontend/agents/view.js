// The Agents page: MCP clients, the access policy, approvals and the audit
// trail. Everything it shows comes from agentData; when the broker is not in
// this build the page says so quietly and the local MCP config still works.

const agents = { timer: null, watching: false, profile: "", audit: { text: "", decision: "" }, auditRows: [], auditJobs: [] };

const agentClients = ["claude-desktop", "claude-code", "opencode", "cursor", "zed", "vscode", "windsurf", "jetbrains", "codex"];
const agentClientNames = {
  "claude-desktop": "Claude Desktop",
  "claude-code": "Claude Code",
  opencode: "OpenCode",
  cursor: "Cursor",
  zed: "Zed",
  vscode: "VS Code",
  windsurf: "Windsurf",
  jetbrains: "JetBrains",
  codex: "Codex",
};

// agentSnippet mirrors internal/mcp/config.go: the same entry that
// `perekat mcp config <client>` prints, with perekat taken from PATH.
function agentSnippet(client) {
  const stdio = { command: "perekat", args: ["mcp"] };
  let doc;
  switch (client) {
    case "claude-desktop":
    case "claude-code":
    case "vscode":
    case "windsurf":
    case "jetbrains":
      doc = { mcpServers: { perekat: stdio } };
      break;
    case "cursor":
      doc = { mcpServers: { perekat: { type: "stdio", ...stdio } } };
      break;
    case "opencode":
      doc = { mcp: { servers: { perekat: { type: "local", command: ["perekat", "mcp"] } } } };
      break;
    case "zed":
      doc = { context_servers: { perekat: { command: "perekat", args: ["mcp"], env: {} } } };
      break;
    case "codex":
      return '[mcp_servers.perekat]\ncommand = "perekat"\nargs = ["mcp"]\n';
    default:
      return "";
  }
  return JSON.stringify(doc, null, 2) + "\n";
}

const agentButton = (label, action, extra) => h("button", { type: "button", class: "button" + (extra ? " " + extra : ""), onclick: action }, label);

function agentCard(title, hint, ...children) {
  return h("div", { class: "card agent-card" }, h("h2", {}, title), hint ? h("p", { class: "muted small" }, hint) : null, ...children);
}

// agentNote is one calm line about a route that is not connected yet.
function agentNote(r) {
  if (r && r.missing) return h("p", { class: "muted small" }, t("agentUnavailable"));
  if (r && r.error) return h("p", { class: "bad small" }, r.error);
  return null;
}

function agentFail(r) {
  if (r && r.error) toast(r.error, true);
  else toast(t("agentNotReady"), true);
}

async function agentCopy(text) {
  try {
    await api.Copy(text);
    toast(t("copied"));
  } catch (err) {
    toast(String(err), true);
  }
}

// MCP

function agentMCPCard(mcp) {
  const value = (mcp.ok && mcp.value) || null;
  const snippet = h("pre", { class: "code-line agent-config" });
  const client = h(
    "select",
    { id: "agent-client", onchange: () => (snippet.textContent = agentSnippet(client.value)) },
    ...agentClients.map((c) => h("option", { value: c }, agentClientNames[c] || c)),
  );
  snippet.textContent = agentSnippet(client.value);

  const http = h("input", {
    type: "checkbox",
    class: "switch",
    checked: !!(value && value.http),
    disabled: !value,
    onchange: async (e) => {
      const r = await agentData.saveMCP(e.target.checked);
      if (!r.ok) {
        e.target.checked = !e.target.checked;
        return agentFail(r);
      }
      toast(t("saved"));
    },
  });

  const tokenLine =
    value && value.token
      ? h(
          "div",
          { class: "row agent-token-line" },
          h("span", { class: "muted small" }, t("agentToken")),
          h("code", { class: "code-line agent-token" }, "••••" + String(value.token).slice(-4)),
          agentButton(t("agentCopyToken"), () => agentCopy(value.token)),
        )
      : null;

  return agentCard(
    t("agentMCP"),
    t("agentMCPHint"),
    h("label", { class: "agent-field" }, t("agentClient"), client),
    snippet,
    h(
      "div",
      { class: "row agent-row" },
      agentButton(t("agentCopyConfig"), () => agentCopy(snippet.textContent)),
      agentButton(t("agentCheck"), async () => {
        const r = await agentData.checkMCP();
        if (!r.ok) return agentFail(r);
        const out = r.value || {};
        if (out.ok === false) toast(t("agentMCPFailed", out.detail || ""), true);
        else toast(t("agentMCPChecked"));
      }),
    ),
    h(
      "label",
      { class: "switch-line" },
      h("span", {}, t("agentHTTP"), h("span", { class: "muted small block" }, t("agentHTTPHint") + (value && value.addr ? " · " + value.addr : ""))),
      http,
    ),
    tokenLine,
    agentNote(mcp),
  );
}

// Policy

// agentPolicyShown marks the profile in force in the segmented control, so a
// change made elsewhere (the one-click 403 fix of the preview) is visible
// without rendering the page again and losing the chat.
function agentPolicyShown(profile) {
  agents.profile = profile || "";
  for (const b of document.querySelectorAll(".segments .segment")) {
    const on = b.getAttribute("data-profile") === agents.profile;
    b.classList.toggle("active", on);
    b.setAttribute("aria-pressed", on ? "true" : "false");
  }
}

function agentPolicyCard(policy) {
  const value = (policy.ok && policy.value) || null;
  let chosen = value ? value.policy || "workspace" : "";
  agents.profile = chosen;
  const choices = [
    ["read-only", t("agentReadOnly")],
    ["workspace", t("agentWorkspace")],
    ["interactive", t("agentInteractive")],
  ];
  const segments = h(
    "div",
    { class: "segments", role: "group", "aria-label": t("agentPolicy") },
    ...choices.map(([code, label]) =>
      h(
        "button",
        {
          type: "button",
          class: "segment" + (chosen === code ? " active" : ""),
          "data-profile": code,
          "aria-pressed": chosen === code ? "true" : "false",
          disabled: !value,
          onclick: async (e) => {
            const button = e.currentTarget;
            const r = await agentData.savePolicy({ policy: code });
            if (!r.ok) return agentFail(r);
            chosen = code;
            for (const b of segments.children) {
              const on = b === button;
              b.classList.toggle("active", on);
              b.setAttribute("aria-pressed", on ? "true" : "false");
            }
            agents.profile = code;
            toast(t("agentSaved"));
          },
        },
        label,
      ),
    ),
  );
  const roots = h("input", { id: "agent-roots", value: value ? (value.roots || []).join(", ") : "", disabled: !value, placeholder: "/home/user/Documents" });
  const recipes = h("input", { id: "agent-recipes", value: value ? (value.recipes || []).join(", ") : "", disabled: !value, placeholder: "build, test" });
  const save = agentButton(t("agentSave"), async () => {
    const split = (x) => x.value.split(",").map((s) => s.trim()).filter(Boolean);
    // agents.profile may have been raised by the one-click 403 fix without the
    // page being rendered again; saving must not put the old profile back.
    const r = await agentData.savePolicy({ policy: agents.profile || chosen, roots: split(roots), recipes: split(recipes) });
    if (!r.ok) return agentFail(r);
    toast(t("agentSaved"));
  });
  return agentCard(
    t("agentPolicy"),
    t("agentPolicyHint"),
    segments,
    h("label", {}, t("agentRoots"), roots, h("span", { class: "muted small" }, t("agentRootsHint"))),
    h("label", {}, t("agentRecipes"), recipes),
    h("div", { class: "row between" }, h("span", {}), save),
    agentNote(policy),
  );
}

// Approvals

// agentDeciding holds the approvals whose answer is on its way. The periodic
// reload leaves them alone, so a card never vanishes from under the finger.
const agentDeciding = new Set();

function agentApprovalsCard() {
  return h(
    "div",
    { id: "agent-approvals-card", class: "card agent-card", hidden: true },
    h("h2", {}, t("agentApprovals") + " ", h("span", { id: "agent-approvals-count", class: "agent-count" }, "")),
    h("div", { id: "agent-approvals", class: "agent-approvals" }),
  );
}

// agentApprovalRow is one request. The compact form is used for tablet
// gestures: the summary, then exactly Approve and Deny.
function agentApprovalRow(a, opts) {
  const compact = !!(opts && opts.compact);
  const id = a.id !== undefined ? a.id : a.ID;
  const req = a.request || a;
  const when = a.createdAt || a.created || a.time || a.ts;
  const errorLine = h("p", { class: "agent-approval-error bad small", hidden: true });
  const decide = async (decision, button) => {
    if (agentDeciding.has(id)) return;
    agentDeciding.add(id);
    const buttons = [...row.querySelectorAll("button")];
    for (const b of buttons) b.disabled = true;
    if (button) button.classList.add("busy");
    row.setAttribute("aria-busy", "true");
    const r = await agentData.decide(id, decision);
    agentDeciding.delete(id);
    row.removeAttribute("aria-busy");
    if (!r.ok) {
      for (const b of buttons) b.disabled = false;
      if (button) button.classList.remove("busy");
      errorLine.hidden = false;
      errorLine.textContent = r.error || t("agentNotReady");
      return;
    }
    row.classList.add("decided");
    toast(t("agentDecided"));
    setTimeout(() => {
      agentLoadApprovals();
      if (typeof agentLoadGestureApprovals === "function") agentLoadGestureApprovals();
    }, 180);
  };
  const buttons = compact
    ? [agentButton(t("agentAllow"), () => decide("allow_once", buttons[0]), "primary"), agentButton(t("agentDeny"), () => decide("deny", buttons[1]), "quiet")]
    : [
        agentButton(t("agentAllow"), () => decide("allow_once", buttons[0]), "primary"),
        agentButton(t("agentAllow15"), () => decide("allow_15m", buttons[1])),
        agentButton(t("agentDeny"), () => decide("deny", buttons[2]), "quiet"),
      ];
  const what = req.summary || [req.tool, req.path].filter(Boolean).join(" · ");
  const meta = [req.device, req.action, !compact && when ? agentTime(when) : ""].filter(Boolean).join(" · ");
  const row = h(
    "div",
    { class: "agent-approval" + (compact ? " compact" : ""), title: compact && when ? agentTime(when) : "" },
    h("div", { class: "agent-approval-text" }, h("div", { class: "agent-approval-title" }, what || t("agentAction")), meta ? h("div", { class: "muted small" }, meta) : null, errorLine),
    h("div", { class: "row agent-approval-actions" }, ...buttons),
  );
  return row;
}

async function agentLoadApprovals() {
  const card = $("agent-approvals-card");
  const list = $("agent-approvals");
  if (!card || !list || agentDeciding.size) return;
  const r = await agentData.approvals();
  const items = r.ok && Array.isArray(r.value) ? r.value : [];
  card.hidden = !items.length;
  const count = $("agent-approvals-count");
  if (count) count.textContent = items.length ? String(items.length) : "";
  if (!items.length) {
    list.replaceChildren();
    return;
  }
  list.replaceChildren(...items.map((a) => agentApprovalRow(a)));
}

// Audit and tasks

function agentTime(ts) {
  const date = typeof ts === "number" ? new Date(ts < 1e12 ? ts * 1000 : ts) : new Date(ts);
  if (isNaN(date)) return String(ts || "");
  return date.toLocaleTimeString(language, { hour: "2-digit", minute: "2-digit" });
}

function agentTaskRow(j) {
  const ratio = typeof j.progress === "number" ? j.progress : j.state === "done" ? 1 : 0;
  const fill = h("i", {});
  fill.style.width = Math.round(Math.max(0, Math.min(1, ratio)) * 100) + "%";
  const name = j.recipe || j.service || j.name || j.tool || j.id || "";
  return h(
    "div",
    { class: "agent-task" },
    h("span", { class: "agent-task-name" }, name),
    h("span", { class: "muted small" }, [j.device, j.state, j.message].filter(Boolean).join(" · ")),
    h("span", { class: "agent-task-bar" }, fill),
  );
}

function agentAuditCard() {
  const filter = agents.audit;
  const search = h("input", {
    type: "search",
    value: filter.text,
    placeholder: t("agentAuditSearch"),
    oninput: (e) => {
      filter.text = e.target.value;
      agentRenderAudit();
    },
  });
  const decision = h(
    "select",
    {
      onchange: (e) => {
        filter.decision = e.target.value;
        agentRenderAudit();
      },
    },
    h("option", { value: "", selected: filter.decision === "" }, t("agentAllDecisions")),
    ...["allow", "ask", "deny"].map((d) => h("option", { value: d, selected: filter.decision === d }, d)),
  );
  return h(
    "div",
    { class: "card agent-card" },
    h("h2", {}, t("agentAudit")),
    h("div", { class: "row agent-row" }, h("label", { class: "agent-field" }, t("agentSearch"), search), h("label", { class: "agent-field" }, t("agentDecision"), decision)),
    h("div", { id: "agent-audit", class: "agent-audit" }),
  );
}

async function agentLoadAudit() {
  const [audit, tasks] = await Promise.all([agentData.audit(), agentData.tasks()]);
  agents.auditRows = audit.ok && Array.isArray(audit.value) ? audit.value : [];
  const status = tasks.ok && tasks.value ? tasks.value : {};
  agents.auditJobs = [...(status.compute || []), ...(status.tasks || [])];
  agentRenderAudit();
}

// agentRenderAudit draws the cached entries through the current filter, so
// typing never re-fetches.
function agentRenderAudit() {
  const box = $("agent-audit");
  if (!box) return;
  const all = agents.auditRows;
  const rows = agentData.filterAudit ? agentData.filterAudit(all, agents.audit) : all;
  const jobs = agents.auditJobs;
  const out = [];
  if (rows.length) {
    out.push(
      h(
        "table",
        { class: "agent-table" },
        h("thead", {}, h("tr", {}, h("th", {}, t("agentTime")), h("th", {}, t("agentAction")), h("th", {}, t("agentDevice")), h("th", {}, t("agentDecision")))),
        h(
          "tbody",
          {},
          ...rows.slice(0, 12).map((r) =>
            h(
              "tr",
              {},
              h("td", { class: "muted" }, agentTime(r.ts || r.time)),
              h("td", {}, r.tool || r.action || ""),
              h("td", { class: "muted" }, r.device || ""),
              h("td", {}, h("span", { class: "agent-decision " + (r.decision === "deny" ? "deny" : r.decision === "ask" ? "ask" : "allow") }, r.decision || "")),
            ),
          ),
        ),
      ),
    );
  }
  if (jobs.length) out.push(h("h3", {}, t("agentTasks")), ...jobs.map(agentTaskRow));
  if (!out.length) out.push(h("p", { class: "muted small" }, all.length ? t("agentNoMatches") : t("agentNoAudit")));
  box.replaceChildren(...out);
}

async function renderAgents() {
  if (!agents.watching && typeof perekatEvents !== "undefined") {
    agents.watching = true;
    perekatEvents.on("approval.requested", agentLoadApprovals);
    perekatEvents.on("approval.decided", agentLoadApprovals);
    perekatEvents.on("approval.requested", agentLoadGestureApprovals);
    perekatEvents.on("approval.decided", agentLoadGestureApprovals);
    perekatEvents.on("task.state", agentLoadAudit);
  }
  clearInterval(agents.timer);
  agents.timer = setInterval(() => {
    if (view.kind !== "agents") {
      clearInterval(agents.timer);
      agents.timer = null;
      return;
    }
    agentLoadApprovals();
    agentLoadGestureApprovals();
    agentLoadAudit();
    agentPaintStatus();
  }, 4000);

  const [policy, mcp, models, adb] = await Promise.all([agentData.policy(), agentData.mcp(), agentData.models(), agentData.adbDevices()]);
  return h(
    "div",
    { class: "page agents" },
    h("header", {}, h("span", { class: "head-icon", icon: "agent" }), h("div", { class: "head-text" }, h("h1", {}, t("agentsTitle")), h("p", { class: "muted" }, t("agentsIntro")))),
    h("div", { class: "body" }, agentStatusCard(models, adb), agentLocalAICard(models), agentMCPCard(mcp), agentPolicyCard(policy), agentApprovalsCard(), agentAuditCard()),
  );
}
