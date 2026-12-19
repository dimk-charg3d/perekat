// The "Local AI (offline)" block of the Agents page: the local model endpoint,
// an offline-ready indicator, a chat with the quick "check the tablet" button,
// the frame of a device screen and the approval cards of tablet gestures.
//
// It shows only what the daemon answers. A route that is not there is said
// quietly, never answered with made-up data. The frame is a small state
// machine (localFrameReducer) kept apart from the DOM, so its states can be
// exercised with mocks in preview_test.mjs without a tablet.

const localAI = {
  messages: [],
  busy: false,
  capturing: false,
  endpoint: "",
  model: "",
  target: "",
  stick: true,
  models: null,
  adb: { devices: [], error: "", missing: false },
  frame: { status: "empty", url: "", type: "", error: "", code: "", httpStatus: 0, at: 0, device: "", zoom: 1 },
};

const LOCAL_ZOOM_MIN = 1;
const LOCAL_ZOOM_MAX = 4;
const LOCAL_ZOOM_STEP = 0.25;
const LOCAL_LONG = 700;

function localClampZoom(z) {
  const n = Number(z);
  if (!isFinite(n)) return LOCAL_ZOOM_MIN;
  return Math.min(LOCAL_ZOOM_MAX, Math.max(LOCAL_ZOOM_MIN, Math.round(n * 100) / 100));
}

// localFrameReducer is the pure state of the preview: one event in, the next
// state out. "forbidden" is kept apart from "error" because it is the one the
// page can fix by itself: raise the profile, then repeat the request.
function localFrameReducer(frame, event) {
  switch (event.type) {
    case "begin":
      return { ...frame, status: "loading", error: "", code: "", httpStatus: 0, device: event.device !== undefined ? event.device : frame.device };
    case "frame":
      return { ...frame, status: "ready", url: event.url || "", type: event.mime || "", error: "", code: "", httpStatus: 0, at: event.at || 0, device: event.device || frame.device };
    case "error": {
      const forbidden = event.status === 403 || /^needs_/.test(event.code || "");
      return { ...frame, status: forbidden ? "forbidden" : "error", error: event.error || "", code: event.code || "", httpStatus: event.status || 0, url: "", at: 0 };
    }
    case "missing":
      return { ...frame, status: "missing", error: event.error || "", code: "", httpStatus: 0, url: "", at: 0 };
    case "empty":
      return { ...frame, status: "empty", url: "", error: "", code: "", httpStatus: 0, at: 0 };
    case "zoom":
      return { ...frame, zoom: localClampZoom(event.zoom !== undefined ? event.zoom : frame.zoom + (event.by || 0)) };
    default:
      return frame;
  }
}

// localFrameFrom turns one answer of agentData.screen into an event. It stays
// free of the DOM and of the clock, so a test can pass its own time.
function localFrameFrom(frame, answer, device, now) {
  if (answer && answer.missing) return localFrameReducer(frame, { type: "missing" });
  if (!answer || !answer.ok) {
    return localFrameReducer(frame, {
      type: "error",
      status: answer && answer.status,
      code: answer && answer.code,
      error: (answer && answer.error) || "",
    });
  }
  let url = answer.value;
  let type = "";
  if (answer.value && typeof answer.value === "object") {
    url = answer.value.url || "";
    type = answer.value.type || "";
  }
  if (!url) return localFrameReducer(frame, { type: "error" });
  return localFrameReducer(frame, { type: "frame", url, mime: type, at: now || 0, device });
}

// Chat

function localMessage(role, text) {
  const message = { role, text, at: Date.now(), el: null, textEl: null, moreEl: null, streaming: false, done: false };
  localAI.messages.push(message);
  return message;
}

function localPaintMessage(m) {
  if (m.textEl) m.textEl.textContent = m.text;
  if (m.moreEl) {
    const long = m.text.length > LOCAL_LONG || m.text.split("\n").length > 12;
    m.moreEl.hidden = !long;
    if (m.el) {
      m.el.classList.toggle("clampable", long);
      if (!long) m.el.classList.remove("expanded");
    }
  }
  if (m.el) {
    m.el.classList.toggle("waiting", !!m.streaming && !m.text);
    m.el.classList.toggle("done", !!m.done);
    m.el.setAttribute("aria-busy", m.streaming ? "true" : "false");
  }
}

function localBubble(m) {
  const text = h("div", { class: "agent-chat-text" }, m.text);
  const more = h(
    "button",
    {
      type: "button",
      class: "agent-chat-more",
      hidden: true,
      onclick: () => {
        const open = m.el.classList.toggle("expanded");
        more.textContent = open ? t("agentChatLess") : t("agentChatMore");
      },
    },
    t("agentChatMore"),
  );
  const el = h("div", { class: "agent-chat-msg " + m.role, title: m.at ? agentTime(m.at) : "" }, text, more);
  m.el = el;
  m.textEl = text;
  m.moreEl = more;
  localPaintMessage(m);
  return el;
}

let localFlushPending = false;
const localDirty = new Set();

function localScheduleChat() {
  if (localFlushPending) return;
  localFlushPending = true;
  const run = () => {
    localFlushPending = false;
    localFlushChat();
  };
  if (typeof requestAnimationFrame === "function") requestAnimationFrame(run);
  else setTimeout(run, 16);
}

function localTouch(m) {
  localDirty.add(m);
  localScheduleChat();
}

function localAtBottom(box) {
  return box.scrollHeight - box.scrollTop - box.clientHeight < 24;
}

// localFind looks a node up in a card that is not attached yet, or in the page.
function localFind(root, id) {
  return (root || document).querySelector("#" + id);
}

function localScrollChat(box) {
  if (!box) return;
  if (localAI.stick) box.scrollTop = box.scrollHeight;
  const jump = (box.parentElement || document).querySelector("#agent-chat-jump");
  if (jump) jump.hidden = localAI.stick || !localAI.messages.length;
}

// localFlushChat writes at most one frame per animation frame: deltas only
// change the text of the message that is streaming, never rebuild the log.
function localFlushChat(root) {
  const box = localFind(root, "agent-local-log");
  if (!box) {
    localDirty.clear();
    return;
  }
  const empty = box.querySelector(".agent-chat-empty");
  if (localAI.messages.length) {
    if (empty) empty.remove();
  } else if (!empty) {
    box.prepend(h("p", { class: "agent-chat-empty muted small" }, t("agentChatEmpty")));
  }
  for (const m of localAI.messages) if (!m.el) box.append(localBubble(m));
  for (const m of localDirty) localPaintMessage(m);
  localDirty.clear();
  localScrollChat(box);
}

// localAnnounce is the one line a screen reader hears: the stream itself is
// never read token by token, only its start and its finished answer.
function localAnnounce(text, root) {
  const node = localFind(root, "agent-chat-status");
  if (node) node.textContent = text || "";
}

function localSetBusy(on, root) {
  const log = localFind(root, "agent-local-log");
  if (log) log.setAttribute("aria-busy", on ? "true" : "false");
  const send = localFind(root, "agent-local-send");
  if (send) {
    send.disabled = on;
    send.classList.toggle("busy", on);
  }
}

// localAsk sends one question and appends the streamed answer.
async function localAsk(question) {
  if (localAI.busy || !question) return;
  localAI.busy = true;
  localAI.stick = true;
  localMessage("user", question);
  const answer = localMessage("assistant", "");
  answer.streaming = true;
  localSetBusy(true);
  localAnnounce(t("agentChatBusy"));
  localFlushChat();
  try {
    const r = await agentData.ask({ question, device: localTarget() || "tablet", endpoint: localAI.endpoint, model: localAI.model }, (delta) => {
      answer.text += delta;
      localTouch(answer);
    });
    if (!r.ok) {
      answer.role = "note";
      answer.text = r.missing ? t("agentLocalMissing") : r.error || t("agentNotReady");
    } else if (r.value && typeof r.value.text === "string") {
      answer.text = r.value.text;
    } else if (typeof r.value === "string") {
      answer.text = r.value;
    }
    if (!answer.text) {
      answer.role = "note";
      answer.text = t("agentLocalEmpty");
    }
  } finally {
    answer.streaming = false;
    answer.done = true;
    localAI.busy = false;
    localSetBusy(false);
    localAnnounce(answer.text.length > 240 ? answer.text.slice(0, 240) + "…" : answer.text);
    localTouch(answer);
    localFlushChat();
  }
}

// Devices and status

function localTargets() {
  const out = [];
  for (const d of localAI.adb.devices || []) {
    if (d.state === "offline") continue;
    out.push({ id: "adb:" + d.serial, name: d.model || d.serial, kind: "adb", state: d.state });
  }
  const devices = typeof state !== "undefined" && state && Array.isArray(state.devices) ? state.devices : [];
  for (const d of devices) {
    if (!d.connected) continue;
    out.push({ id: d.id, name: d.name || d.id, kind: "perekat", state: "device" });
  }
  return out;
}

function localTarget() {
  const list = localTargets();
  if (localAI.target && list.some((x) => x.id === localAI.target)) return localAI.target;
  return list.length ? list[0].id : "";
}

function localTargetName(id) {
  const item = localTargets().find((x) => x.id === id);
  return item ? item.name : id || "";
}

function localPaintTargets(root) {
  const select = localFind(root, "agent-preview-target");
  if (!select) return;
  const list = localTargets();
  const chosen = localTarget();
  select.replaceChildren(
    ...(list.length
      ? list.map((x) => h("option", { value: x.id, selected: x.id === chosen }, x.name + (x.kind === "adb" ? " · ADB" : "")))
      : [h("option", { value: "", disabled: true, selected: true }, t("agentStatusNone"))]),
  );
  select.disabled = !list.length;
  const capture = localFind(root, "agent-preview-capture");
  if (capture) capture.disabled = !list.length;
}

function agentChip(label, sub, kind, title) {
  return h(
    "span",
    { class: "agent-chip" + (kind ? " " + kind : ""), title: title || "" },
    h("i", { class: "dot" + (kind === "on" ? " on" : kind === "wait" ? " wait" : kind === "bad" ? " bad" : "") }),
    h("span", { class: "agent-chip-label" }, label),
    sub ? h("span", { class: "agent-chip-sub" }, sub) : null,
  );
}

function agentModelChips(models) {
  if (!models) return [agentChip(t("agentStatusModel"), "", "")];
  if (!models.ok) {
    if (models.missing) return [agentChip(t("agentStatusModel"), t("agentLocalNotConnected"), "")];
    return [agentChip(t("agentStatusModel"), models.error || "", "bad", models.error)];
  }
  const list = Array.isArray(models.value) ? models.value : [];
  if (!list.length) return [agentChip(t("agentStatusModel"), t("agentStatusNone"), "")];
  return list.map((e) => agentChip((e && e.baseURL) || t("agentStatusModel"), t("agentLocalModelsCount", ((e && e.models) || []).length), "on"));
}

function agentDeviceChips() {
  const devices = typeof state !== "undefined" && state && Array.isArray(state.devices) ? state.devices : [];
  if (!devices.length) return [agentChip(t("agentStatusDevices"), t("agentStatusNone"), "")];
  return devices.map((d) => {
    const on = d.connected && d.paired;
    const kind = on ? "on" : d.connected || d.pairing ? "wait" : "";
    const what = d.connected ? (d.paired ? t("online") : t("notPaired")) : d.pairing ? t("waitingPair") : t("offline");
    return agentChip(d.name || d.id, what, kind);
  });
}

function agentADBChips() {
  const a = localAI.adb;
  if (a.missing) return [h("span", { class: "muted small" }, t("agentStatusADBHidden"))];
  if (a.error) return [agentChip(t("agentStatusADB"), a.error, "bad", a.error)];
  if (!a.devices.length) return [agentChip(t("agentStatusADB"), t("agentStatusNone"), "")];
  return a.devices.map((d) => {
    const kind = d.state === "device" ? "on" : d.state === "unauthorized" ? "wait" : "bad";
    const what = d.state === "device" ? d.serial : d.state === "unauthorized" ? t("agentStatusUnauthorized") : d.state;
    return agentChip(d.model || d.serial, what, kind, d.serial);
  });
}

// agentPaintStatus redraws the chips from what is already known: it never
// runs adb itself, so the four-second timer can call it freely.
function agentPaintStatus() {
  const models = $("agent-model-chips");
  if (models) models.replaceChildren(...agentModelChips(localAI.models));
  const devices = $("agent-device-chips");
  if (devices) devices.replaceChildren(...agentDeviceChips());
  const adb = $("agent-adb-chips");
  if (adb) adb.replaceChildren(...agentADBChips());
}

// agentLoadDevices reads the ADB device list and repaints everything that
// depends on it. It is called when the page opens and by the refresh button.
async function agentLoadDevices() {
  const r = await agentData.adbDevices();
  if (r.ok && Array.isArray(r.value)) localAI.adb = { devices: r.value, error: "", missing: false };
  else localAI.adb = { devices: [], error: r.error || "", missing: !!r.missing };
  agentPaintStatus();
  localPaintTargets();
}

// agentStatusCard is the one calm strip of what is connected: the model, the
// Perekat devices and the Android devices over ADB.
function agentStatusCard(models, adb) {
  localAI.models = models;
  if (adb) {
    if (adb.ok && Array.isArray(adb.value)) localAI.adb = { devices: adb.value, error: "", missing: false };
    else localAI.adb = { devices: [], error: adb.error || "", missing: !!adb.missing };
  }
  return h(
    "div",
    { class: "card agent-card agent-status" },
    h(
      "div",
      { class: "agent-status-head" },
      h("h2", {}, t("agentStatus")),
      h("button", {
        type: "button",
        class: "icon-button",
        icon: "refresh",
        title: t("agentStatusRefresh"),
        "aria-label": t("agentStatusRefresh"),
        onclick: agentLoadDevices,
      }),
    ),
    h("div", { class: "agent-status-group" }, h("span", { class: "agent-status-label" }, t("agentStatusModel")), h("div", { id: "agent-model-chips", class: "agent-chips" }, ...agentModelChips(models))),
    h("div", { class: "agent-status-group" }, h("span", { class: "agent-status-label" }, t("agentStatusDevices")), h("div", { id: "agent-device-chips", class: "agent-chips" }, ...agentDeviceChips())),
    h("div", { class: "agent-status-group" }, h("span", { class: "agent-status-label" }, t("agentStatusADB")), h("div", { id: "agent-adb-chips", class: "agent-chips" }, ...agentADBChips())),
  );
}

function localEndpointField(models) {
  const list = models && models.ok && Array.isArray(models.value) ? models.value : [];
  const endpoints = [...new Set(list.map((e) => e && e.baseURL).filter(Boolean))];
  const modelNames = [...new Set(list.flatMap((e) => (e && e.models) || []))];
  if (localAI.endpoint && !endpoints.includes(localAI.endpoint)) endpoints.unshift(localAI.endpoint);
  if (localAI.model && !modelNames.includes(localAI.model)) modelNames.unshift(localAI.model);
  const disabled = !endpoints.length;

  const endpoint = h(
    "select",
    { id: "agent-local-endpoint", disabled, onchange: (e) => (localAI.endpoint = e.target.value) },
    ...(endpoints.length ? endpoints : ["http://127.0.0.1:8080"]).map((url) => h("option", { value: url, selected: url === localAI.endpoint }, url)),
  );
  const model = h(
    "select",
    { id: "agent-local-model", disabled: !modelNames.length, onchange: (e) => (localAI.model = e.target.value) },
    ...(modelNames.length ? modelNames : ["llava"]).map((name) => h("option", { value: name, selected: name === localAI.model }, name)),
  );
  return h("div", { class: "agent-local-fields" }, h("label", { class: "agent-field" }, t("agentLocalEndpoint"), endpoint), h("label", { class: "agent-field" }, t("agentLocalModel"), model));
}

// Preview

function localShow(id, on, root) {
  const node = localFind(root, id);
  if (node) node.hidden = !on;
}

function localApplyZoom(root) {
  const stage = localFind(root, "agent-preview-stage");
  const img = localFind(root, "agent-local-preview");
  const canvas = localFind(root, "agent-preview-canvas");
  const zoomLabel = localFind(root, "agent-preview-zoom");
  if (!stage || !img || !canvas || img.hidden || !img.naturalWidth) return;
  const sw = Math.max(1, stage.clientWidth - 24);
  const sh = Math.max(1, stage.clientHeight - 24);
  const fit = Math.min(sw / img.naturalWidth, sh / img.naturalHeight, 1);
  const w = Math.max(1, Math.round(img.naturalWidth * fit));
  const hh = Math.max(1, Math.round(img.naturalHeight * fit));
  const z = localAI.frame.zoom;
  canvas.style.width = Math.round(w * z) + "px";
  canvas.style.height = Math.round(hh * z) + "px";
  img.style.width = Math.round(w * z) + "px";
  img.style.height = Math.round(hh * z) + "px";
  if (zoomLabel) zoomLabel.textContent = Math.round(z * 100) + "%";
  const zoomIn = localFind(root, "agent-preview-zoom-in");
  if (zoomIn) zoomIn.disabled = z >= LOCAL_ZOOM_MAX;
  const zoomOut = localFind(root, "agent-preview-zoom-out");
  if (zoomOut) zoomOut.disabled = z <= LOCAL_ZOOM_MIN;
  const fitButton = localFind(root, "agent-preview-fit");
  if (fitButton) fitButton.disabled = false;
}

function localSetZoom(by) {
  localAI.frame = localFrameReducer(localAI.frame, { type: "zoom", by });
  localApplyZoom();
}

function localRenderPreview(root) {
  const f = localAI.frame;
  const img = localFind(root, "agent-local-preview");
  if (img) {
    if (f.url) {
      if (img.getAttribute("src") !== f.url) img.src = f.url;
      img.hidden = false;
    } else {
      img.hidden = true;
      img.removeAttribute("src");
    }
  }
  localShow("agent-preview-empty", f.status === "empty", root);
  localShow("agent-preview-missing", f.status === "missing", root);
  localShow("agent-preview-loading", f.status === "loading" && !f.url, root);
  localShow("agent-preview-error", f.status === "error", root);
  localShow("agent-preview-permission", f.status === "forbidden", root);
  const stage = localFind(root, "agent-preview-stage");
  if (stage) stage.setAttribute("aria-busy", f.status === "loading" ? "true" : "false");
  const error = localFind(root, "agent-preview-error-text");
  if (error) error.textContent = f.error || t("agentPreviewFailed");
  const permission = localFind(root, "agent-preview-permission-text");
  if (permission) permission.textContent = f.error || t("agentPermissionTitle");
  // A wrong token is a 403 that a profile change cannot fix: offer only the
  // retry of the frame, not the switch.
  const sw = localFind(root, "agent-permission-switch");
  if (sw) {
    sw.hidden = localForbiddenAction(f.error) === "retry";
    // Keep the switching text while the save is on its way.
    if (sw.getAttribute("aria-busy") !== "true") sw.textContent = localPermissionLabel(f);
  }
  const at = localFind(root, "agent-preview-at");
  if (at) at.textContent = f.status === "ready" && f.at ? t("agentPreviewAt", agentTime(f.at)) : "";
  const hint = localFind(root, "agent-preview-empty-hint");
  if (hint) hint.textContent = localTargets().length ? t("agentPreviewEmptyHint") : t("agentPreviewNoDevice");
  const stateText = localFind(root, "agent-preview-state");
  if (stateText) {
    stateText.textContent =
      f.status === "loading"
        ? t("agentPreviewLoading")
        : f.status === "ready"
          ? localTargetName(f.device)
          : f.status === "forbidden"
            ? t("agentPermissionTitle")
            : f.status === "error"
              ? t("agentPreviewFailed")
              : f.status === "missing"
                ? t("agentPreviewMissing")
                : "";
  }
  if (f.status === "ready") setTimeout(() => localApplyZoom(root), 0);
}

// localForbiddenAction says what a 403 offers: raising the profile fixes a
// missing permission, but not a wrong token, so that one only gets a retry.
function localForbiddenAction(error) {
  return /wrong token/i.test(error || "") ? "retry" : "switch";
}

// localPermissionProfile is the profile a 403 asks for. Reading a screen needs
// workspace; a tablet gesture needs interactive, and workspace alone would not
// fix it, so the second step of read-only -> workspace -> interactive is taken
// in one click rather than two failed ones.
function localPermissionProfile(frame) {
  return frame && frame.code === "needs_interactive" ? "interactive" : "workspace";
}

// localPermissionLabel names the switch for the profile actually asked for.
function localPermissionLabel(frame) {
  return localPermissionProfile(frame) === "interactive" ? t("agentPermissionSwitchInteractive") : t("agentPermissionSwitch");
}

// localAllowAndRetry is the one-click 403 fix: raise the access profile the
// 403 asks for, say so in the policy card, then repeat the very same capture.
// The page is never rendered again, so the chat and the frame stay in place.
async function localAllowAndRetry(button) {
  if (!button || button.disabled) return;
  const profile = localPermissionProfile(localAI.frame);
  button.disabled = true;
  button.setAttribute("aria-busy", "true");
  button.textContent = t("agentPermissionSwitching");
  try {
    const r = await agentData.savePolicy({ policy: profile });
    if (!r.ok) {
      toast(t("agentPermissionFailed", r.error || ""), true);
      return;
    }
    if (typeof agentPolicyShown === "function") agentPolicyShown((r.value && r.value.policy) || profile);
    toast(t("agentSaved"));
    await localPreview(localAI.frame.device);
  } finally {
    button.disabled = false;
    button.removeAttribute("aria-busy");
    button.textContent = localPermissionLabel(localAI.frame);
  }
}

// localPreview captures one frame. The tablet is not attached here, so the
// live picture is BLOCKED; the states below are exercised with mocks.
async function localPreview(device, announce) {
  if (localAI.capturing) return;
  const target = device || localTarget();
  if (!target) {
    localAI.frame = localFrameReducer(localAI.frame, { type: "empty" });
    localRenderPreview();
    return;
  }
  localAI.capturing = true;
  const old = localAI.frame.url;
  localAI.frame = localFrameReducer(localAI.frame, { type: "begin", device: target });
  localRenderPreview();
  try {
    const r = await agentData.screen(target);
    localAI.frame = localFrameFrom(localAI.frame, r, target, Date.now());
    if (old && old !== localAI.frame.url && old.startsWith("blob:")) URL.revokeObjectURL(old);
    localRenderPreview();
    if (announce && (localAI.frame.status === "error" || localAI.frame.status === "forbidden")) {
      const note = localMessage("note", t("agentPreviewFailed") + (localAI.frame.error ? ": " + localAI.frame.error : ""));
      note.done = true;
      localTouch(note);
    }
  } finally {
    localAI.capturing = false;
  }
}

// localCheckTablet is the quick button: look at the tablet, then ask about it.
async function localCheckTablet() {
  if (!localTarget()) {
    toast(t("agentPreviewNoDevice"), true);
    return;
  }
  await localPreview(undefined, true);
  await localAsk(t("agentLocalCheckTabletPrompt"));
}

function localPreviewPanel() {
  const img = h("img", { id: "agent-local-preview", class: "agent-shot", alt: t("agentLocalScreenshot"), hidden: true });
  img.addEventListener("load", () => localApplyZoom());
  img.addEventListener("error", () => {
    if (localAI.frame.status !== "ready") return;
    localAI.frame = localFrameReducer(localAI.frame, { type: "error" });
    localRenderPreview();
  });
  const stage = h("div", { id: "agent-preview-stage", class: "agent-preview-stage", tabindex: "0", "aria-label": t("agentPreview") }, h("div", { id: "agent-preview-canvas", class: "agent-preview-canvas" }, img));
  const notes = h(
    "div",
    { class: "agent-preview-notes" },
    h("div", { id: "agent-preview-empty", class: "agent-preview-note" }, h("span", {}, t("agentPreviewEmpty")), h("span", { id: "agent-preview-empty-hint", class: "muted small" }, t("agentPreviewEmptyHint"))),
    h("div", { id: "agent-preview-missing", class: "agent-preview-note", hidden: true }, h("span", { class: "muted small" }, t("agentPreviewMissing"))),
    h("div", { id: "agent-preview-loading", class: "agent-preview-note", hidden: true }, h("span", { class: "agent-preview-spinner" }), h("span", { class: "muted small" }, t("agentPreviewLoading"))),
    h(
      "div",
      { id: "agent-preview-error", class: "agent-preview-note bad", hidden: true, role: "alert" },
      h("span", { id: "agent-preview-error-text" }, t("agentPreviewFailed")),
      h("button", { type: "button", class: "button", onclick: () => localPreview(localAI.frame.device) }, t("agentPreviewRetry")),
    ),
    h(
      "div",
      { id: "agent-preview-permission", class: "agent-preview-note", hidden: true },
      h("strong", {}, t("agentPermissionTitle")),
      h("span", { id: "agent-preview-permission-text", class: "muted small" }, ""),
      h("button", { type: "button", id: "agent-permission-switch", class: "button primary", onclick: (e) => localAllowAndRetry(e.currentTarget) }, t("agentPermissionSwitch")),
    ),
  );
  return h(
    "div",
    { class: "agent-preview" },
    h(
      "div",
      { class: "agent-preview-head" },
      h("span", { class: "agent-preview-title" }, t("agentPreview")),
      h("select", { id: "agent-preview-target", class: "agent-preview-target", "aria-label": t("agentPreviewTarget"), onchange: (e) => (localAI.target = e.target.value) }),
      h("span", { id: "agent-preview-state", class: "agent-preview-state muted small" }, ""),
      h("button", { type: "button", id: "agent-preview-refresh", class: "icon-button", icon: "refresh", title: t("agentPreviewRefresh"), "aria-label": t("agentPreviewRefresh"), onclick: () => localPreview() }),
    ),
    h("div", { class: "agent-preview-view" }, stage, notes),
    h(
      "div",
      { class: "agent-preview-tools" },
      h("button", { type: "button", id: "agent-preview-zoom-out", class: "button quiet", title: t("agentPreviewZoomOut"), "aria-label": t("agentPreviewZoomOut"), disabled: true, onclick: () => localSetZoom(-LOCAL_ZOOM_STEP) }, "−"),
      h("button", { type: "button", id: "agent-preview-zoom", class: "agent-preview-zoom", title: t("agentPreviewFit"), onclick: () => { localAI.frame = localFrameReducer(localAI.frame, { type: "zoom", zoom: 1 }); localApplyZoom(); } }, "100%"),
      h("button", { type: "button", id: "agent-preview-zoom-in", class: "button quiet", title: t("agentPreviewZoomIn"), "aria-label": t("agentPreviewZoomIn"), disabled: true, onclick: () => localSetZoom(LOCAL_ZOOM_STEP) }, "+"),
      h("button", { type: "button", id: "agent-preview-fit", class: "button quiet", disabled: true, onclick: () => { localAI.frame = localFrameReducer(localAI.frame, { type: "zoom", zoom: 1 }); localApplyZoom(); } }, t("agentPreviewFit")),
      h("button", { type: "button", id: "agent-preview-capture", class: "button primary", onclick: () => localPreview() }, t("agentLocalLook")),
      h("span", { id: "agent-preview-at", class: "muted small" }, ""),
    ),
  );
}

function agentLocalAICard(models) {
  // The page was rendered again: the messages keep their text, the elements
  // are new, so they are taken from the log once more.
  for (const m of localAI.messages) {
    m.el = null;
    m.textEl = null;
    m.moreEl = null;
  }
  const input = h("textarea", { id: "agent-local-input", rows: 1, placeholder: t("agentLocalPlaceholder"), "aria-label": t("agentLocalPlaceholder") });
  const send = () => {
    const question = input.value.trim();
    if (!question || localAI.busy) return;
    input.value = "";
    localAsk(question);
  };
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      send();
    }
  });
  const log = h("div", { id: "agent-local-log", class: "agent-chat-log", role: "log", "aria-label": t("agentLocalAI"), "aria-live": "polite", "aria-relevant": "additions", "aria-busy": "false", tabindex: "0" }, ...localAI.messages.map(localBubble));
  log.addEventListener(
    "scroll",
    () => {
      localAI.stick = localAtBottom(log);
      const jump = $("agent-chat-jump");
      if (jump) jump.hidden = localAI.stick || !localAI.messages.length;
    },
    { passive: true },
  );
  const jump = h(
    "button",
    {
      type: "button",
      id: "agent-chat-jump",
      class: "agent-chat-jump",
      hidden: true,
      onclick: () => {
        localAI.stick = true;
        localScrollChat(log);
      },
    },
    t("agentChatLatest"),
  );
  const card = agentCard(
    t("agentLocalAI"),
    t("agentLocalHint"),
    localReadyLine(models),
    localEndpointField(models),
    h("div", { class: "agent-chat" }, log, jump, h("p", { id: "agent-chat-status", class: "sr-only", role: "status", "aria-live": "polite" }, "")),
    localPreviewPanel(),
    h("div", { class: "agent-chat-input" }, input, h("button", { type: "button", id: "agent-local-send", class: "button primary", onclick: send }, t("agentLocalSend"))),
    h("div", { class: "row agent-row" }, agentButton(t("agentLocalCheckTablet"), localCheckTablet), agentButton(t("agentLocalLook"), () => localPreview())),
    h("div", { id: "agent-local-approvals-card", class: "agent-local-approvals", hidden: true }, h("h3", {}, t("agentLocalGestures")), h("div", { id: "agent-local-approvals", class: "agent-approvals" })),
  );
  localPaintTargets(card);
  localRenderPreview(card);
  localFlushChat(card);
  localSetBusy(localAI.busy, card);
  return card;
}

// localReadyLine is the calm state of the local model: a dot and one sentence.
function localReadyLine(models) {
  const dot = (cls) => h("i", { class: "agent-local-dot" + (cls ? " " + cls : "") });
  if (models && models.ok) {
    const list = Array.isArray(models.value) ? models.value : [];
    const count = list.reduce((n, e) => n + ((e && e.models) || []).length, 0);
    return h("div", { class: "agent-local-head" }, dot("on"), h("span", {}, t("agentLocalReady") + (count ? " · " + t("agentLocalModelsCount", count) : "")));
  }
  if (models && models.error) {
    return h("div", { class: "agent-local-head" }, dot("off"), h("span", { class: "muted small" }, models.error));
  }
  return h("div", { class: "agent-local-head" }, dot(), h("span", { class: "muted small" }, t("agentLocalNotConnected")));
}

// isGestureApproval reports whether an approval is a tablet gesture rather
// than, say, a file write.
function isGestureApproval(a) {
  const req = (a && a.request) || a || {};
  const tool = String(req.tool || "");
  return tool.startsWith("device_") && tool !== "device_ui_tree";
}

// agentLoadGestureApprovals fills the gesture cards of the local AI block
// from the broker's real approval list.
async function agentLoadGestureApprovals() {
  const card = $("agent-local-approvals-card");
  const list = $("agent-local-approvals");
  if (!card || !list || agentDeciding.size) return;
  const r = await agentData.approvals();
  const items = r.ok && Array.isArray(r.value) ? r.value.filter(isGestureApproval) : [];
  card.hidden = !items.length;
  const title = card.querySelector("h3");
  if (title) title.textContent = t("agentLocalGestures") + (items.length ? " · " + items.length : "");
  list.replaceChildren(...items.map((a) => agentApprovalRow(a, { compact: true })));
}
