// The "Local AI (offline)" block of the Agents page: the local model endpoint,
// an offline-ready indicator, a chat with the quick "check the tablet" button,
// the attached screenshot and the approval cards of tablet gestures.
//
// It shows only what the daemon answers. In this build there is no chat route
// yet, so the chat says so and points at `perekat ask`; the screenshot uses the
// real /screen endpoint and the gesture approvals come from the real broker.

const localAI = { messages: [], busy: false, shotURL: "", shotType: "", endpoint: "", model: "" };

function localMessage(role, text) {
  const message = { role, text };
  localAI.messages.push(message);
  return message;
}

function localBubble(m) {
  return h("div", { class: "agent-chat-msg " + m.role }, m.text);
}

function localRefreshLog() {
  const box = $("agent-local-log");
  if (!box) return;
  box.replaceChildren(...localAI.messages.map(localBubble));
  box.scrollTop = box.scrollHeight;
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

// localAsk sends one question and appends the streamed answer.
async function localAsk(question) {
  if (localAI.busy || !question) return;
  localAI.busy = true;
  localMessage("user", question);
  const answer = localMessage("assistant", "");
  localRefreshLog();
  try {
    const r = await agentData.ask({ question, device: "tablet", endpoint: localAI.endpoint, model: localAI.model }, (delta) => {
      answer.text += delta;
      localRefreshLog();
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
    localAI.busy = false;
    localRefreshLog();
  }
}

// localPreview shows the attached screenshot, or hides the frame when the
// route is not there.
async function localPreview(device) {
  const img = $("agent-local-preview");
  const r = await agentData.screen(device || "");
  if (!img) return;
  if (!r.ok || !r.value) {
    img.hidden = true;
    if (r.error) toast(r.error, true);
    return;
  }
  let url = r.value;
  let type = "";
  if (typeof r.value === "object") {
    url = r.value.url || "";
    type = r.value.type || "";
  }
  if (!url) {
    img.hidden = true;
    return;
  }
  if (localAI.shotURL && localAI.shotURL.startsWith("blob:") && localAI.shotURL !== url) URL.revokeObjectURL(localAI.shotURL);
  localAI.shotURL, localAI.shotType = url, type;
  img.src = url;
  img.hidden = false;
}

// localCheckTablet is the quick button: look at the tablet, then ask about it.
async function localCheckTablet() {
  await localPreview("tablet");
  await localAsk(t("agentLocalCheckTabletPrompt"));
}

function agentLocalAICard(models) {
  const input = h("textarea", { id: "agent-local-input", rows: 1, placeholder: t("agentLocalPlaceholder") });
  const send = () => {
    const question = input.value.trim();
    input.value = "";
    localAsk(question);
  };
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      send();
    }
  });
  return agentCard(
    t("agentLocalAI"),
    t("agentLocalHint"),
    localReadyLine(models),
    localEndpointField(models),
    h("div", { class: "agent-chat" }, h("div", { id: "agent-local-log", class: "agent-chat-log" }, ...localAI.messages.map(localBubble))),
    h("img", { id: "agent-local-preview", class: "agent-shot", hidden: true, alt: t("agentLocalScreenshot") }),
    h("div", { class: "agent-chat-input" }, input, agentButton(t("agentLocalSend"), send, "primary")),
    h(
      "div",
      { class: "row agent-row" },
      agentButton(t("agentLocalCheckTablet"), localCheckTablet),
      agentButton(t("agentLocalLook"), () => localPreview("tablet")),
    ),
    h("div", { id: "agent-local-approvals-card", class: "agent-local-approvals", hidden: true }, h("h3", {}, t("agentLocalGestures")), h("div", { id: "agent-local-approvals", class: "agent-approvals" })),
  );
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
  if (!card || !list) return;
  const r = await agentData.approvals();
  const items = r.ok && Array.isArray(r.value) ? r.value.filter(isGestureApproval) : [];
  card.hidden = !items.length;
  list.replaceChildren(...items.map(agentApprovalRow));
}
