// Checks the frame state machine of local.js with mocks, without a browser or
// a tablet. Run it with: node --test internal/ui/frontend/agents/preview_test.mjs
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const here = dirname(fileURLToPath(import.meta.url));
const context = vm.createContext({});
const source = readFileSync(join(here, "local.js"), "utf8") + "\n;globalThis.__local = { localFrameReducer, localFrameFrom, localClampZoom, localForbiddenAction, localPermissionProfile, localAI };";
vm.runInContext(source, context, { filename: "local.js" });
const { localFrameReducer, localFrameFrom, localClampZoom, localForbiddenAction, localPermissionProfile } = context.__local;

// loadData runs agents/data.js in a context with the window it expects. In
// the desktop window the calls are bindings on window.go.main.App; there is
// no fetch and no location hash to read.
function loadData({ app = {}, runtime } = {}) {
  const ctx = vm.createContext({ api: { web: false }, window: { go: { main: { App: app } }, runtime }, location: { hash: "" } });
  const code = readFileSync(join(here, "data.js"), "utf8") + "\n;globalThis.__agentData = agentData;";
  vm.runInContext(code, ctx, { filename: "data.js" });
  return ctx.__agentData;
}

const empty = () => ({ status: "empty", url: "", error: "", code: "", httpStatus: 0, at: 0, device: "", zoom: 1 });

test("a capture begins without losing the frame already shown", () => {
  const shown = localFrameReducer(empty(), { type: "frame", url: "blob:old", at: 10, device: "adb:t" });
  const loading = localFrameReducer(shown, { type: "begin", device: "adb:t" });
  assert.equal(loading.status, "loading");
  assert.equal(loading.url, "blob:old");
});

test("a frame becomes the state and keeps its time and device", () => {
  const next = localFrameReducer(empty(), { type: "frame", url: "blob:new", mime: "image/png", at: 42, device: "adb:t" });
  assert.equal(next.status, "ready");
  assert.equal(next.url, "blob:new");
  assert.equal(next.type, "image/png");
  assert.equal(next.at, 42);
  assert.equal(next.device, "adb:t");
});

test("a 403 is forbidden, not a plain error", () => {
  const next = localFrameReducer(empty(), { type: "error", status: 403, code: "needs_workspace", error: "reading a device screen needs the workspace profile" });
  assert.equal(next.status, "forbidden");
  assert.equal(next.code, "needs_workspace");
  assert.equal(next.httpStatus, 403);
  assert.equal(next.url, "");
});

test("a needs_workspace code is enough even without an HTTP status", () => {
  assert.equal(localFrameReducer(empty(), { type: "error", code: "needs_workspace" }).status, "forbidden");
  assert.equal(localFrameReducer(empty(), { type: "error", code: "needs_interactive" }).status, "forbidden");
});

test("other failures stay errors and carry the message", () => {
  const next = localFrameReducer(empty(), { type: "error", status: 502, error: "capture failed" });
  assert.equal(next.status, "error");
  assert.equal(next.error, "capture failed");
});

test("a missing route is quiet, not an error", () => {
  assert.equal(localFrameReducer(empty(), { type: "missing" }).status, "missing");
});

test("agentData answers map onto the state machine", () => {
  const forbidden = localFrameFrom(empty(), { ok: false, status: 403, code: "needs_workspace", error: "no" }, "adb:t", 5);
  assert.equal(forbidden.status, "forbidden");
  const missing = localFrameFrom(empty(), { ok: false, missing: true }, "adb:t", 5);
  assert.equal(missing.status, "missing");
  const object = localFrameFrom(empty(), { ok: true, value: { url: "blob:x", type: "image/png" } }, "adb:t", 5);
  assert.equal(object.status, "ready");
  assert.equal(object.url, "blob:x");
  assert.equal(object.at, 5);
  const text = localFrameFrom(empty(), { ok: true, value: "data:image/png;base64,AA" }, "adb:t", 5);
  assert.equal(text.url, "data:image/png;base64,AA");
  const blank = localFrameFrom(empty(), { ok: true, value: "" }, "adb:t", 5);
  assert.equal(blank.status, "error");
});

test("a 403 offers the profile switch unless the token is wrong", () => {
  assert.equal(localForbiddenAction("reading a device screen needs the workspace profile"), "switch");
  assert.equal(localForbiddenAction(""), "switch");
  assert.equal(localForbiddenAction("wrong token"), "retry");
});

test("zoom stays between 100% and 400%", () => {
  assert.equal(localClampZoom(0), 1);
  assert.equal(localClampZoom(9), 4);
  assert.equal(localClampZoom(1.5), 1.5);
  assert.equal(localClampZoom("nonsense"), 1);
  const zoomed = localFrameReducer(localFrameReducer(empty(), { type: "zoom", by: 0.25 }), { type: "zoom", by: 10 });
  assert.equal(zoomed.zoom, 4);
});

test("the one-click fix takes the profile the 403 asks for", () => {
  // read-only -> workspace for a screen, then workspace -> interactive for a
  // gesture: each click asks for exactly the profile that was missing.
  assert.equal(localPermissionProfile(localFrameReducer(empty(), { type: "error", status: 403, code: "needs_workspace" })), "workspace");
  assert.equal(localPermissionProfile(localFrameReducer(empty(), { type: "error", status: 403, code: "needs_interactive" })), "interactive");
  assert.equal(localPermissionProfile(empty()), "workspace");
});

test("a desktop Screen 403 keeps its code for the one-click fix", async () => {
  for (const code of ["needs_workspace", "needs_interactive"]) {
    const data = loadData({ app: { Screen: async () => { throw code + ": the profile is too narrow"; } } });
    const answer = await data.screen("adb:t");
    assert.equal(answer.ok, false);
    assert.equal(answer.status, 403);
    assert.equal(answer.code, code);
  }
});

test("a desktop Screen failure without a code stays a plain error", async () => {
  const data = loadData({ app: { Screen: async () => { throw new Error("capture failed"); } } });
  const answer = await data.screen("adb:t");
  assert.equal(answer.ok, false);
  assert.equal(answer.status, 0);
  assert.equal(answer.code, "");
});

test("a desktop Ask streams through the Wails event and unsubscribes", async () => {
  const seen = [];
  let handler = null;
  let off = 0;
  const runtime = {
    EventsOn(name, callback) {
      assert.equal(name, "agent:ask:delta");
      handler = callback;
      return () => {
        off++;
      };
    },
  };
  const app = {
    Ask: async () => {
      handler("he");
      handler("llo");
      return { text: "hello" };
    },
  };
  const data = loadData({ app, runtime });
  const answer = await data.ask({ question: "q" }, (delta) => seen.push(delta));
  assert.deepEqual(seen, ["he", "llo"]);
  assert.equal(off, 1);
  assert.equal(answer.ok, true);
  assert.equal(answer.value.text, "hello");
});

test("a desktop Ask unsubscribes even when it fails", async () => {
  let off = 0;
  const runtime = {
    EventsOn: () => () => {
      off++;
    },
  };
  const data = loadData({ app: { Ask: async () => { throw "model: no server"; } }, runtime });
  const answer = await data.ask({ question: "q" }, () => {});
  assert.equal(off, 1);
  assert.equal(answer.ok, false);
  assert.equal(answer.code, "model");
});

test("audit filters mirror the CLI", () => {
  const data = loadData();
  const rows = [
    { ts: "2026-12-20T10:00:00Z", client: "claude-code", tool: "device_tap", device: "tablet", decision: "allow", frame: "f1" },
    { ts: "2026-12-20T10:01:00Z", client: "cursor", tool: "fs_read", device: "phone", decision: "deny", reason: "outside roots" },
    { ts: "2026-12-20T10:02:00Z", client: "claude-code", tool: "fs_write", device: "tablet", decision: "deny", error: "disk full" },
  ];
  assert.equal(data.filterAudit(rows, {}).length, 3);
  assert.equal(data.filterAudit(rows, { agent: "CLAUDE" }).length, 2);
  assert.equal(data.filterAudit(rows, { device: "phone" }).length, 1);
  assert.equal(data.filterAudit(rows, { action: "device_" }).length, 1);
  assert.equal(data.filterAudit(rows, { decision: "DENY" }).length, 2);
  assert.equal(data.filterAudit(rows, { text: "outside" }).length, 1);
  assert.equal(data.filterAudit(rows, { since: "2026-12-20T10:01:00Z", until: "2026-12-20T10:02:00Z" }).length, 2);
  assert.equal(data.filterAudit(rows, { agent: "claude", decision: "deny" }).length, 1);
  assert.equal(data.filterAudit(null, {}).length, 0);
});

