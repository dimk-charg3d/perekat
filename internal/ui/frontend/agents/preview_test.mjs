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
const source = readFileSync(join(here, "local.js"), "utf8") + "\n;globalThis.__local = { localFrameReducer, localFrameFrom, localClampZoom, localForbiddenAction, localAI };";
vm.runInContext(source, context, { filename: "local.js" });
const { localFrameReducer, localFrameFrom, localClampZoom, localForbiddenAction } = context.__local;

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
