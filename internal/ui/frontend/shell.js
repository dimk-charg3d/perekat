// The shell of the interface: the small DOM helpers, icons, shared state,
// the router and the periodic refresh. The pages themselves are in
// devices.js, files/, pad.js, sync.js and clip.js.

const api = window.go ? window.go.main.App : httpApi();
const $ = (id) => document.getElementById(id);

const icon = (paths) =>
  `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">${paths}</svg>`;
const icons = {
  phone: icon('<rect x="7" y="2" width="10" height="20" rx="2.5"/><path d="M11 18h2"/>'),
  laptop: icon('<rect x="4" y="5" width="16" height="11" rx="2"/><path d="M2 20h20"/>'),
  desktop: icon('<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>'),
  remote: icon('<path d="M5 3l14 8-6 2-2 6z"/>'),
  file: icon('<path d="M12 16V4M7 9l5-5 5 5M5 20h14"/>'),
  ping: icon('<path d="M6 9a6 6 0 0 1 12 0c0 6 2 7 2 7H4s2-1 2-7M10 20a2 2 0 0 0 4 0"/>'),
  ring: icon('<path d="M4 9v6h4l5 4V5L8 9zM16.5 8.5a5 5 0 0 1 0 7M19 6a8.5 8.5 0 0 1 0 12"/>'),
  cloud: icon('<path d="M7 18a4 4 0 0 1-.6-7.96A6 6 0 0 1 18 9.5a4.25 4.25 0 0 1-.5 8.5z"/>'),
  settings: icon('<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1"/>'),
  refresh: icon('<path d="M20 11a8 8 0 0 0-14.3-4.3L4 9M4 4v5h5M4 13a8 8 0 0 0 14.3 4.3L20 15M20 20v-5h-5"/>'),
  trash: icon('<path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13"/>'),
  folder: icon('<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>'),
  doc: icon('<path d="M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM14 3v5h5"/>'),
  download: icon('<path d="M12 4v12M7 11l5 5 5-5M5 20h14"/>'),
  rename: icon('<path d="M4 20h4L19 9l-4-4L4 16zM13.5 6.5l4 4"/>'),
  move: icon('<path d="M5 12h14M13 6l6 6-6 6"/>'),
  up: icon('<path d="M12 19V5M6 11l6-6 6 6"/>'),
  back: icon('<path d="M19 12H5M11 6l-6 6 6 6"/>'),
  forward: icon('<path d="M5 12h14M13 6l6 6-6 6"/>'),
  grid: icon('<rect x="4" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="13.5" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="4" y="13.5" width="6.5" height="6.5" rx="1.5"/><rect x="13.5" y="13.5" width="6.5" height="6.5" rx="1.5"/>'),
  list: icon('<path d="M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01"/>'),
  sort: icon('<path d="M4 7h16M7 12h10M10 17h4"/>'),
  plus: icon('<path d="M12 5v14M5 12h14"/>'),
  folderPlus: icon('<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM12 11v5M9.5 13.5h5"/>'),
  upload: icon('<path d="M12 16V4M7 9l5-5 5 5M5 20h14"/>'),
  copy: icon('<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>'),
  cut: icon('<circle cx="6" cy="18" r="2.5"/><circle cx="18" cy="18" r="2.5"/><path d="M7.5 16L18 4M16.5 16L6 4"/>'),
  paste: icon('<path d="M9 4h6v3H9zM9 5H6a1 1 0 0 0-1 1v13a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V6a1 1 0 0 0-1-1h-3"/>'),
  home: icon('<path d="M4 11l8-7 8 7v8a1 1 0 0 1-1 1h-4v-6h-6v6H5a1 1 0 0 1-1-1z"/>'),
  image: icon('<rect x="3" y="5" width="18" height="14" rx="2"/><circle cx="8.5" cy="10" r="1.5"/><path d="M21 16l-5-5-8 8"/>'),
  video: icon('<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M10 9.5v5l4.5-2.500z"/>'),
  audio: icon('<path d="M9 18V6l10-2v12"/><circle cx="6.500" cy="18" r="2.500"/><circle cx="16.500" cy="16" r="2.500"/>'),
  share: icon('<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v3M3 7v10a2 2 0 0 0 2 2h6"/><circle cx="18" cy="17" r="3.200"/><path d="M14.800 17h6.400M18 13.800c1.200 1 1.200 5.400 0 6.400M18 13.800c-1.200 1-1.200 5.400 0 6.400"/>'),
  disk: icon('<rect x="3" y="13" width="18" height="7" rx="2"/><path d="M5.500 13l2-8h9l2 8M7 16.500h.01"/>'),
  close: icon('<path d="M6 6l12 12M18 6L6 18"/>'),
  check: icon('<path d="M5 12.500l4.500 4.500L19 7.500"/>'),
  open: icon('<path d="M14 4h6v6M20 4l-9 9M18 14v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4"/>'),
  pdf: icon('<path d="M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM14 3v5h5M8.500 16.500c2-1 3.500-4 3.500-6 0 3 2 5 4 5.500-2.500 0-5 .500-7.500 .500z"/>'),
  office: icon('<path d="M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM14 3v5h5M9 12h6M9 15h6M9 18h4"/>'),
  archive: icon('<path d="M5 4h14a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1zM12 4v2M12 8v2M12 12v2M10.500 16h3v2h-3z"/>'),
  code: icon('<path d="M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM14 3v5h5M10.500 12.500L8.500 15l2 2.500M13.500 12.500l2 2.500-2 2.500"/>'),
  search: icon('<circle cx="11" cy="11" r="6.500"/><path d="M16 16l4.500 4.500"/>'),
  star: icon('<path d="M12 3.500l2.600 5.400 5.900 .800-4.300 4.100 1 5.900-5.200-2.800-5.200 2.800 1-5.900-4.300-4.100 5.900-.800z"/>'),
  info: icon('<circle cx="12" cy="12" r="9"/><path d="M12 11v5.500M12 7.500v.010"/>'),
  split: icon('<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16"/>'),
  play: icon('<path d="M6 4.500v15l8-7.500zM16 5v14M20 5v14"/>'),
  next: icon('<path d="M5 5v14l10-7zM19 5v14"/>'),
  prev: icon('<path d="M19 5v14L9 12zM5 5v14"/>'),
  volup: icon('<path d="M4 9v6h4l5 4V5L8 9zM17 9v6M14 12h6"/>'),
  voldown: icon('<path d="M4 9v6h4l5 4V5L8 9zM15 12h5"/>'),
  mute: icon('<path d="M4 9v6h4l5 4V5L8 9zM16 9.500l5 5M21 9.500l-5 5"/>'),
  sync: icon('<path d="M4 8h13l-3-3M20 16H7l3 3"/>'),
  lock: icon('<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>'),
  blank: icon(""),
  palette: icon('<path d="M12 3a9 9 0 1 0 0 18c1.2 0 2-.9 2-2 0-1.5 1-2 2.2-2H18a3 3 0 0 0 3-3c0-6-4-11-9-11z"/><circle cx="8" cy="11" r="1"/><circle cx="12" cy="8" r="1"/><circle cx="16" cy="11" r="1"/>'),
  agent: icon('<path d="M12 3l7 4v10l-7 4-7-4V7z"/><circle cx="12" cy="12" r="3"/>'),
};

// h builds an element. Names and other texts that come from the network only
// ever go in as text, never as markup.
function h(tag, props, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (key === "class") node.className = value;
    else if (key === "icon") node.innerHTML = icons[value] || icons.desktop;
    else if (value === null) continue;
    else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else if (value !== false && value !== undefined) node.setAttribute(key, value === true ? "" : value);
  }
  node.append(...children.filter((c) => c !== null && c !== undefined && c !== false));
  return node;
}

let state = null;
let snapshot = "";
// On a narrow screen the list of devices and the page of one are two
// screens rather than two columns; "home" is the list.
const narrow = window.matchMedia("(max-width: 900px)");
let view = narrow.matches ? { kind: "home" } : { kind: "device", id: null };
// Crossing the breakpoint swaps which screen is shown, not only its styles,
// so re-apply the current view instead of waiting for the next refresh.
narrow.addEventListener("change", () => {
  document.body.classList.toggle("detail", view.kind !== "home");
  if (view.kind === "files") {
    if (fm.tabs.length) layout();
  } else if (state) render();
});
let failures = 0;
// build is the version of perekat, shown under the name of this device.
let build = "";

// Every device has its own colour: the one the user chose, or one picked
// from the palette by the device id so that it stays the same.
const palette = ["#5aa9ff", "#4cd08a", "#f2c14e", "#ff8f4d", "#ff6b6b", "#f17ac6", "#a78bfa", "#3fd0c9", "#e6e8ea"];
let colors = {};
let pickerOpen = false;

function colorOf(id) {
  if (colors[id]) return colors[id];
  let sum = 0;
  for (const ch of id) sum = (sum * 31 + ch.charCodeAt(0)) >>> 0;
  return palette[sum % (palette.length - 1)];
}

function tinted(node, id) {
  node.style.setProperty("--accent", colorOf(id));
  return node;
}

function toast(text, bad) {
  const node = h("div", { class: "toast" + (bad ? " bad" : "") }, text);
  $("toasts").append(node);
  setTimeout(() => node.classList.add("gone"), bad ? 6000 : 2800);
  setTimeout(() => node.remove(), bad ? 6300 : 3100);
}

// run performs an action, reports its failure and, if given, its success.
async function run(action, done) {
  try {
    const result = await action();
    const message = typeof done === "function" ? done(result) : done;
    if (message) toast(message);
  } catch (err) {
    toast(String(err), true);
  }
  refresh();
}

function formatSize(bytes) {
  const units = language === "ru" ? ["Б", "КБ", "МБ", "ГБ"] : ["B", "KB", "MB", "GB"];
  let i = 0;
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return (i === 0 ? bytes : bytes.toFixed(1)) + " " + units[i];
}

const formatKey = (key) => key.slice(0, 4) + " " + key.slice(4);

function shortStatus(d) {
  if (d.pairing === "incoming") return t("wantsPair");
  if (d.pairing === "requested") return t("waitingPair");
  if (!d.connected) return t("offline");
  const status = !d.paired ? t("notPaired") : d.relayed ? t("online") + ", " + t("viaServer") : t("online");
  return d.foreign ? status + " · KDE Connect" : status;
}

function longStatus(d) {
  const parts = [shortStatus(d)];
  if (d.connected && !d.relayed && d.addr) parts.push(d.addr);
  if (d.battery) parts.push(d.battery.currentCharge + "%" + (d.battery.isCharging ? ", " + t("charging") : ""));
  return parts.join(" · ");
}

const dotClass = (d) => "dot" + (d.pairing ? " wait" : d.connected && d.paired ? " on" : "");

// linkBadge is the compact channel indicator of a device: LAN or relay and,
// when the daemon reports it, the round-trip time. The details stay in the
// tooltip; a device that dropped after being online says it is reconnecting.
const wasOnline = new Set();
function linkBadge(d) {
  if (d.connected) {
    wasOnline.add(d.id);
    const ms = [d.rttMs, d.latencyMs, d.link && d.link.rttMs].find((x) => typeof x === "number" && x >= 0);
    const channel = d.relayed ? t("linkRelay") : t("linkLan");
    return h("span", { class: "link-badge" + (d.relayed ? " relay" : ""), title: t("linkHint") + " · " + longStatus(d) }, h("i", { class: "dot" }), channel + (ms === undefined ? "" : " · " + Math.round(ms) + " ms"));
  }
  if (!d.paired || !wasOnline.has(d.id)) return null;
  return h("span", { class: "link-badge reconnecting", title: t("linkReconnectHint") }, t("reconnecting"));
}

// Navigation and refresh

const backHome = () => h("button", { class: "back-home", onclick: () => show({ kind: "home" }) }, h("span", { class: "button-icon", icon: "back" }), t("devices"));

async function show(next) {
  view = next;
  document.body.classList.toggle("detail", view.kind !== "home");
  renderSidebar();
  if (view.kind === "home") return $("view").replaceChildren();
  if (view.kind === "relay") {
    $("view").replaceChildren(renderRelay());
    updateRelay();
  } else if (view.kind === "files") {
    await fmShow(view.id, view.path);
  } else if (view.kind === "clipboard") {
    $("view").replaceChildren(renderClips());
  } else if (view.kind === "sync") {
    const d = state.devices.find((x) => x.id === view.id);
    if (!d) return show({ kind: "device", id: view.id });
    try {
      $("view").replaceChildren(await renderSync(d));
    } catch (err) {
      toast(String(err), true);
      return show({ kind: "device", id: view.id });
    }
  } else if (view.kind === "pad") {
    const d = state.devices.find((x) => x.id === view.id);
    if (!d || !d.connected) return show({ kind: "device", id: view.id });
    $("view").replaceChildren(renderPad(d));
  } else if (view.kind === "agents") {
    $("view").replaceChildren(await renderAgents());
    agentLoadApprovals();
    agentLoadGestureApprovals();
    agentLoadAudit();
  } else if (view.kind === "settings") {
    try {
      $("view").replaceChildren(await renderSettings());
    } catch (err) {
      toast(String(err), true);
    }
  } else {
    $("view").replaceChildren(renderDevice());
  }
  if (view.kind !== "files") $("view").prepend(backHome());
}

function render() {
  // Keep a device selected: the chosen one, else the most useful one.
  if (view.kind === "device" && !state.devices.some((d) => d.id === view.id) && !narrow.matches) {
    const best = state.devices.find((d) => d.connected && d.paired) || state.devices.find((d) => d.connected) || state.devices[0];
    view.id = best ? best.id : null;
  }
  // The browser closes when its device goes away.
  if (view.kind === "files" && view.id !== SELF && !state.devices.some((d) => d.id === view.id && d.connected)) {
    show({ kind: "files", id: SELF, path: "" });
  }
  fmState();
  renderSidebar();
  if (view.kind === "device") $("view").replaceChildren(backHome(), renderDevice());
  if (view.kind === "relay") updateRelay();

  const controlled = state.devices.find((d) => d.remote);
  $("remote").hidden = !controlled;
  if (controlled) tinted($("remote"), controlled.id);
  if (controlled) {
    $("remote-title").textContent = t("remoteTitle");
    $("remote-text").textContent = t("remoteText", controlled.name);
    $("remote-hint").textContent = t("remoteHint");
  }
}

async function refresh() {
  try {
    const next = await api.State();
    failures = 0;
    const text = JSON.stringify(next);
    if (text !== snapshot) {
      snapshot = text;
      state = next;
      render();
    }
  } catch (err) {
    // The daemon restarts after some settings change; only a lasting loss is worth a message.
    if (++failures === 6) toast(String(err), true);
  }
}

// The phone's Back button goes up one level here before it leaves the app.
window.perekatBack = () => {
  if (view.kind === "pad" || view.kind === "sync") show({ kind: "device", id: view.id });
  else if (view.kind === "files") {
    if (!fmBack()) show(narrow.matches ? { kind: "home" } : { kind: "device", id: view.id === SELF ? null : view.id });
  } else if (view.kind !== "home" && narrow.matches) show({ kind: "home" });
  else return false;
  return true;
};

// While the mouse is captured the keyboard is the only way back.
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && state && state.devices.some((d) => d.remote)) run(() => api.RemoteOff());
});
$("refresh").addEventListener("click", () => run(() => api.Refresh()));
$("nav-files").addEventListener("click", () => show({ kind: "files", id: SELF, path: "" }));
$("nav-clip").addEventListener("click", () => show({ kind: "clipboard" }));
$("nav-relay").addEventListener("click", () => show({ kind: "relay" }));
$("nav-settings").addEventListener("click", () => show({ kind: "settings" }));
$("nav-agents").addEventListener("click", () => show({ kind: "agents" }));

// The start waits for every script: the first await would otherwise resume
// before the pages that the router calls have been loaded.
window.addEventListener("load", async () => {
  try {
    const settings = await api.Settings();
    language = settings.language;
    colors = settings.colors || {};
  } catch (err) {
    // The default language stays.
  }
  api
    .Version()
    .then((v) => (build = v === "dev" ? "" : v))
    .catch(() => {});
  document.documentElement.lang = language;
  await refresh();
  const first = await api.InitialView();
  if (first === "relay" || first === "settings" || first === "clipboard" || first === "agents") show({ kind: first });
  const usable = first === "device" && state && state.devices.find((d) => d.paired && d.connected);
  if (usable) show({ kind: "device", id: usable.id });
  if (first === "files") show({ kind: "files", id: SELF, path: (await api.InitialPath()) || "" });
  setInterval(refresh, 500);
});
