// The data source of the Agents page, kept in one place so the broker's IPC
// routes can be connected here without touching the view. None of the calls is
// required for the page to open: a route that is not there yet is reported as
// missing, never answered with made-up data.
//
// The Go side is expected to provide (IPC path / desktop binding):
//   GET  /agent/approvals                    AgentApprovals()
//   POST /agent/approvals/{id}/decide        DecideApproval(id, decision)
//   GET  /agent/audit                        AgentAudit()
//   GET  /agent/tasks                        AgentTasks()
//   GET  /agent/policy                       AgentPolicy()
//   PUT  /agent/policy                       SaveAgentPolicy(policy)
//   GET  /agent/mcp                          AgentMCP()
//   PUT  /agent/mcp                          SaveAgentMCP(http)
//   POST /agent/mcp/check                    CheckAgentMCP()
//   GET  /screen?device=<id>                  Screen(id)
//   GET  /adb/devices                        ADBDevices()
//
// A decision is "allow_once", "allow_15m" or "deny" (spec §7.3).
//
// The screenshot is an optional route: the page opens without it and says so,
// exactly as it does for the broker.

const agentData = (() => {
  const web = !!api.web;
  const app = window.go && window.go.main && window.go.main.App;
  const token = () => location.hash.slice(1);

  // errorOf keeps the HTTP status and, when the daemon sent its JSON
  // envelope, the machine-readable code, so the page can act on a 403
  // instead of only printing it.
  function errorOf(text, status, fallback) {
    const out = { ok: false, status: status || 0, code: "", error: text || fallback || "" };
    try {
      const body = JSON.parse(text);
      if (body && body.error) {
        out.code = body.error.code || "";
        out.error = body.error.message || out.error;
      }
    } catch (err) {
      // Plain text, as an older daemon or the token check sends it.
    }
    return out;
  }

  // appError does the same for a binding that throws a string such as
  // "needs_workspace: ...".
  function appError(err) {
    const text = String(err);
    const match = /^([a-z][a-z0-9_]*):\s/.exec(text);
    const code = match ? match[1] : "";
    return { ok: false, status: /forbidden|needs_/.test(code) ? 403 : 0, code, error: text };
  }

  // call resolves to {ok: true, value}, {ok: false, missing: true} when this
  // build has no such route, or {ok: false, status, code, error} when it
  // failed.
  async function call(names, method, path, body, args) {
    if (app) {
      const name = names.find((n) => typeof app[n] === "function");
      if (!name) return { ok: false, missing: true };
      try {
        return { ok: true, value: await app[name](...(args || (body === undefined ? [] : [body]))) };
      } catch (err) {
        return appError(err);
      }
    }
    if (!web) return { ok: false, missing: true };
    try {
      const res = await fetch("/api" + path, {
        method,
        headers: { "X-Perekat-Token": token() },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      if (res.status === 404 || res.status === 405) return { ok: false, missing: true };
      const text = (await res.text()).trim();
      if (!res.ok) return errorOf(text, res.status, res.statusText);
      return { ok: true, value: text ? JSON.parse(text) : null };
    } catch (err) {
      return { ok: false, status: 0, code: "", error: String(err) };
    }
  }

  // auditMatch applies the same filters as `perekat audit`: agent, device and
  // action as case-insensitive substrings, decision exactly, an optional time
  // range and free text over every field.
  function auditMatch(e, f) {
    f = f || {};
    const has = (v, q) => !q || String(v || "").toLowerCase().includes(String(q).toLowerCase());
    if (!has(e.client, f.agent)) return false;
    if (!has(e.device, f.device)) return false;
    if (!has(e.tool || e.action, f.action)) return false;
    if (f.decision && String(e.decision || "").toLowerCase() !== String(f.decision).toLowerCase()) return false;
    const at = Date.parse(e.ts || e.time);
    if (f.since && !isNaN(at) && at < Date.parse(f.since)) return false;
    if (f.until && !isNaN(at) && at > Date.parse(f.until)) return false;
    if (f.text) {
      const all = [e.client, e.tool, e.action, e.device, e.path, e.frame, e.decision, e.outcome, e.reason, e.error].join(" ").toLowerCase();
      if (!all.includes(String(f.text).toLowerCase())) return false;
    }
    return true;
  }

  function auditFilter(rows, f) {
    return (Array.isArray(rows) ? rows : []).filter((e) => auditMatch(e, f));
  }

  return {
    approvals: () => call(["AgentApprovals"], "GET", "/agent/approvals"),
    decide: (id, decision) =>
      call(["DecideApproval"], "POST", "/agent/approvals/" + encodeURIComponent(id) + "/decide", { choice: decision }, [id, decision]),
    audit: () => call(["AgentAudit"], "GET", "/agent/audit"),
    filterAudit: auditFilter,
    matchAudit: auditMatch,
    tasks: () => call(["AgentTasks"], "GET", "/agent/tasks"),
    policy: () => call(["AgentPolicy"], "GET", "/agent/policy"),
    savePolicy: (policy) => call(["SaveAgentPolicy"], "PUT", "/agent/policy", policy),
    mcp: () => call(["AgentMCP"], "GET", "/agent/mcp"),
    saveMCP: (http) => call(["SaveAgentMCP"], "PUT", "/agent/mcp", { http }, [http]),
    checkMCP: () => call(["CheckAgentMCP"], "POST", "/agent/mcp/check"),
    adbDevices: () => call(["ADBDevices"], "GET", "/adb/devices"),
    screen,
  };

  // screen reads one frame of a device. The web API answers a picture, so it
  // becomes an object URL the page can show; a desktop binding may answer a
  // data URI instead.
  async function screen(device) {
    if (app) {
      if (typeof app.Screen !== "function") return { ok: false, missing: true };
      try {
        return { ok: true, value: await app.Screen(device || "") };
      } catch (err) {
        // A binding error is a string such as "needs_workspace: ..."; keep its
        // code and 403 so the page offers the one-click profile switch here
        // as it does in the web API.
        return appError(err);
      }
    }
    if (!web) return { ok: false, missing: true };
    try {
      const res = await fetch("/api/screen?device=" + encodeURIComponent(device || ""), {
        headers: { "X-Perekat-Token": token() },
      });
      if (res.status === 404 || res.status === 405) return { ok: false, missing: true };
      if (!res.ok) return errorOf((await res.text()).trim(), res.status, res.statusText);
      const blob = await res.blob();
      return { ok: true, value: { url: URL.createObjectURL(blob), type: blob.type } };
    } catch (err) {
      return { ok: false, error: String(err) };
    }
  }
})();
