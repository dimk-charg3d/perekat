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
//
// A decision is "allow_once", "allow_15m" or "deny" (spec §7.3).

const agentData = (() => {
  const web = !!api.web;
  const app = window.go && window.go.main && window.go.main.App;
  const token = () => location.hash.slice(1);

  // call resolves to {ok: true, value}, {ok: false, missing: true} when this
  // build has no such route, or {ok: false, error} when it failed.
  async function call(names, method, path, body, args) {
    if (app) {
      const name = names.find((n) => typeof app[n] === "function");
      if (!name) return { ok: false, missing: true };
      try {
        return { ok: true, value: await app[name](...(args || (body === undefined ? [] : [body]))) };
      } catch (err) {
        return { ok: false, error: String(err) };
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
      if (!res.ok) return { ok: false, error: text || res.statusText };
      return { ok: true, value: text ? JSON.parse(text) : null };
    } catch (err) {
      return { ok: false, error: String(err) };
    }
  }

  return {
    approvals: () => call(["AgentApprovals"], "GET", "/agent/approvals"),
    decide: (id, decision) =>
      call(["DecideApproval"], "POST", "/agent/approvals/" + encodeURIComponent(id) + "/decide", { choice: decision }, [id, decision]),
    audit: () => call(["AgentAudit"], "GET", "/agent/audit"),
    tasks: () => call(["AgentTasks"], "GET", "/agent/tasks"),
    policy: () => call(["AgentPolicy"], "GET", "/agent/policy"),
    savePolicy: (policy) => call(["SaveAgentPolicy"], "PUT", "/agent/policy", policy),
    mcp: () => call(["AgentMCP"], "GET", "/agent/mcp"),
    saveMCP: (http) => call(["SaveAgentMCP"], "PUT", "/agent/mcp", { http }, [http]),
    checkMCP: () => call(["CheckAgentMCP"], "POST", "/agent/mcp/check"),
  };
})();
