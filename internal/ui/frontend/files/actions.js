// What the file manager does: navigation, selection, file operations,
// context menus, the phone's Back button and the keyboard.

// Navigation

async function fmGo(dev, path, record, tab) {
  tab = tab || fm.tab;
  const from = tab.res && tab.dev ? { dev: tab.dev, path: tab.res.path } : null;
  let res;
  try {
    res = await api.FS(dev, { op: "list", path });
  } catch (err) {
    // A device that keeps its files to itself still shows its network folders.
    if (path !== "" || dev === SELF) {
      toast(String(err), true);
      return false;
    }
    res = { path: "", parent: "", entries: [], denied: true };
  }
  if (!fm.tabs.includes(tab)) return false;
  if (dev !== tab.dev) {
    tab.places = [];
    api
      .FS(dev, { op: "places" })
      .then((p) => {
        if (tab.dev !== dev) return;
        tab.places = p.entries || [];
        if (res.denied && p.shares && p.shares.length) fmGo(dev, p.shares[0].path, false, tab);
        inTab(tab, drawBar);
        if (tab === fm.tab) drawPlaces();
      })
      .catch(() => {});
  }
  if (record !== false && from && (from.dev !== dev || from.path !== res.path)) {
    tab.back.push(from);
    tab.forward = [];
  }
  Object.assign(tab, { dev, res, selecting: false, renaming: null, filter: "", pathEdit: false });
  tab.selected.clear();
  if (tab === fm.tab) {
    view.id = dev;
    view.path = res.path;
    drawPlaces();
  }
  inTab(tab, drawPane);
  drawTabs();
  return true;
}

const fmReload = (tab) => {
  tab = tab || fm.tab;
  return tab && tab.res ? fmGo(tab.dev, tab.res.path, false, tab) : false;
};

async function fmStep(from, to) {
  const tab = fm.tab;
  const target = from.pop();
  if (!target) return;
  const here = { dev: tab.dev, path: tab.res.path };
  if (await fmGo(target.dev, target.path, false, tab)) to.push(here);
  inTab(tab, drawBar);
}

// reveal opens the folder of a file and shows the file.
async function reveal(dev, path) {
  try {
    const stat = await api.FS(dev, { op: "stat", path });
    if (stat.entry && stat.entry.dir) return fmGo(dev, path);
    if ((await fmGo(dev, parentOf(path))) && stat.entry) preview(stat.entry);
  } catch (err) {
    toast(String(err), true);
  }
}

async function search(query) {
  const tab = fm.tab;
  if (!query || !tab.res.path) return;
  const base = tab.res.search ? tab.res.base : tab.res;
  try {
    const found = await api.FS(tab.dev, { op: "search", path: base.path, to: query });
    if (!fm.tabs.includes(tab)) return;
    tab.res = { ...found, path: base.path, parent: base.parent, search: query, base };
    tab.selected.clear();
    tab.filter = "";
    inTab(tab, drawPane);
  } catch (err) {
    toast(String(err), true);
  }
}

function loadOwnShares() {
  api
    .FS(SELF, { op: "places" })
    .then((p) => {
      fm.ownShares = p.shares || [];
      drawPlaces();
    })
    .catch(() => {});
}

// Entries and selection

function fmEntries() {
  const needle = (fm.filter || "").toLowerCase();
  const list = fm.res.entries.filter((e) => fm.res.search || ((fm.hidden || !e.name.startsWith(".")) && (!needle || e.name.toLowerCase().includes(needle))));
  const { key, dir } = fm.sort;
  const value = (e) => (key === "size" ? e.size : key === "modified" ? e.modified : e.name.toLowerCase());
  return list.sort((a, b) => {
    if (a.dir !== b.dir) return a.dir ? -1 : 1;
    const x = value(a);
    const y = value(b);
    return (x < y ? -1 : x > y ? 1 : a.name.localeCompare(b.name)) * dir;
  });
}

const picked = () => fm.res.entries.filter((e) => fm.selected.has(e.path));

function syncSelection() {
  if (!fm.root) return;
  for (const node of fm.root.querySelectorAll("[data-path]")) node.classList.toggle("sel", fm.selected.has(node.dataset.path));
  if (!fm.selected.size) fm.selecting = false;
  fm.root.classList.toggle("selecting", fm.selecting);
  drawStatus();
}

function select(e, ev) {
  const list = fmEntries();
  if (ev && ev.shiftKey && fm.anchor) {
    const a = list.findIndex((x) => x.path === fm.anchor);
    const b = list.findIndex((x) => x.path === e.path);
    if (a >= 0 && b >= 0) {
      if (!ev.ctrlKey) fm.selected.clear();
      for (let i = Math.min(a, b); i <= Math.max(a, b); i++) fm.selected.add(list[i].path);
      return syncSelection();
    }
  }
  if ((ev && (ev.ctrlKey || ev.metaKey)) || fm.selecting) {
    if (fm.selected.has(e.path)) fm.selected.delete(e.path);
    else fm.selected.add(e.path);
  } else {
    fm.selected.clear();
    fm.selected.add(e.path);
  }
  fm.anchor = e.path;
  syncSelection();
}

function selectAll() {
  for (const e of fmEntries()) fm.selected.add(e.path);
  fm.selecting = coarse.matches;
  syncSelection();
}

// Actions

async function act(action, done) {
  const tabs = shown();
  try {
    await action();
    if (done) toast(done);
  } catch (err) {
    toast(String(err), true);
  }
  for (const tab of tabs) if (fm.tabs.includes(tab) && !tab.res.search) fmReload(tab);
}

function remember(dev, e) {
  fm.recents = [{ dev, name: e.name, path: e.path }, ...fm.recents.filter((r) => r.dev !== dev || r.path !== e.path)].slice(0, 8);
  saveUI();
  drawPlaces();
}

function openEntry(e) {
  if (e.dir) return fmGo(fm.dev, e.path);
  remember(fm.dev, e);
  const kind = kindOf(e);
  // The window plays no video itself; the system's player does it better.
  if (kind !== "doc" && (api.web || (kind !== "video" && kind !== "audio"))) return preview(e);
  if (!api.web) return act(() => api.FSOpen(fm.dev, e.path), fm.dev === SELF ? "" : t("opening", e.name));
  toast(t("noPreview"));
}

function download(entries) {
  const dev = fm.dev;
  act(() => api.FSPaste(dev, entries.map((e) => e.path), SELF, "", false), t("downloading"));
}

function toClip(entries, cut) {
  if (!entries.length) return;
  fm.clip = { dev: fm.dev, paths: entries.map((e) => e.path), cut };
  toast(t(cut ? "cutDone" : "copyDone", entries.length));
  for (const tab of shown()) inTab(tab, drawStatus);
}

function paste(dir) {
  const clip = fm.clip;
  const dev = fm.dev;
  dir = dir || fm.res.path;
  if (!clip || !dir) return;
  if (clip.cut) fm.clip = null;
  act(() => api.FSPaste(clip.dev, clip.paths, dev, dir, clip.cut), t("pasting"));
}

// toOther sends the selection to the folder of the other panel.
function toOther(entries, move) {
  const other = otherTab();
  const dev = fm.dev;
  if (!other || !other.res || !other.res.path || !entries.length) return;
  act(() => api.FSPaste(dev, entries.map((e) => e.path), other.dev, other.res.path, move), t("pasting"));
}

async function removeEntries(entries) {
  if (!entries.length) return;
  const tab = fm.tab;
  const d = fmDevice(tab.dev) || {};
  // A phone has no trash can: what is deleted there is gone.
  if (d.type === "phone") {
    const sure = await ask({ title: t("deleteTitle"), text: t("deleteText", entries.length === 1 ? entries[0].name : t("items", entries.length)), ok: t("deleteForever"), danger: true });
    if (!sure) return;
  }
  act(async () => {
    for (const e of entries) await api.FS(tab.dev, { op: "delete", path: e.path });
  }, t(d.type === "phone" ? "deleted" : "trashed"));
}

async function newFolder() {
  const tab = fm.tab;
  const out = await ask({ title: t("newFolder"), fields: [{ key: "name", label: t("folderName"), value: t("newFolder") }], ok: t("create") });
  if (out && out.name) act(() => api.FS(tab.dev, { op: "mkdir", path: joinPath(tab.res.path, out.name) }));
}

function upload() {
  const dev = fm.dev;
  const dir = fm.res.path;
  if (!api.web) return act(() => api.FSUpload(dev, dir, t("chooseFiles")), "");
  const input = h("input", { type: "file", multiple: true });
  input.addEventListener("change", () => uploadFiles(dev, dir, input.files));
  input.click();
}

function uploadFiles(dev, dir, list) {
  if (!list.length) return;
  const form = new FormData();
  for (const file of list) form.append("file", file, file.name);
  act(() => api.FSUploadForm(dev, dir, form), t("uploaded"));
}

function rename(e) {
  fm.renaming = e.path;
  drawContent();
}

function bookmark(dev, path) {
  if (fm.bookmarks.some((b) => b.dev === dev && b.path === path)) return;
  fm.bookmarks.push({ dev, path, name: baseOf(path) });
  saveUI();
  drawPlaces();
  toast(t("bookmarked"));
}

async function searchPrompt() {
  const out = await ask({ title: t("searchTitle"), text: t("searchText"), fields: [{ key: "query", label: t("searchWhat") }], ok: t("searchGo") });
  if (out && out.query) search(out.query);
}

// properties shows what is known about a file or a folder; the size of a
// folder takes a moment to add up.
function properties(e) {
  const dev = fm.dev;
  const row = (label, value) => h("div", { class: "fm-prop" }, h("span", { class: "muted" }, label), h("span", { class: "fm-prop-value" }, value));
  const size = h("span", { class: "fm-prop-value" }, e.dir ? "…" : formatSize(e.size));
  const disk = h("span", { class: "fm-prop-value" }, "…");
  const date = e.modified ? new Date(e.modified * 1000).toLocaleString(language) : "—";
  const d = fmDevice(dev) || { name: "" };
  ask({
    title: e.name,
    content: h(
      "div",
      { class: "fm-props" },
      row(t("propType"), e.dir ? t("propFolder") : (extOf(e.name) || t("propFile")).toUpperCase()),
      h("div", { class: "fm-prop" }, h("span", { class: "muted" }, t("bySize")), size),
      row(t("byDate"), date),
      row(t("propWhere"), parentOf(e.path)),
      row(t("propDevice"), d.name),
      h("div", { class: "fm-prop" }, h("span", { class: "muted" }, t("propDisk")), disk),
    ),
  });
  api
    .FS(dev, { op: "props", path: e.path })
    .then((p) => {
      if (e.dir) size.textContent = formatSize(p.entry.size) + " · " + t("propFiles", p.count || 0) + (p.truncated ? " +" : "");
      disk.textContent = p.total ? t("propFree", formatSize(p.free), formatSize(p.total)) : "—";
    })
    .catch((err) => (size.textContent = String(err)));
}

async function newShare() {
  const hosts = [];
  if (state.self.deviceType !== "phone") hosts.push({ value: SELF, label: t("thisDeviceShort", state.self.deviceName) });
  for (const d of state.devices) if (d.connected && d.canBrowse && d.type !== "phone") hosts.push({ value: d.id, label: d.name });
  if (!hosts.length) return toast(t("shareNoHost"), true);
  const out = await ask({
    title: t("newShare"),
    text: t("newShareText"),
    fields: [
      { key: "name", label: t("folderName"), value: t("shareDefault") },
      { key: "host", options: hosts },
    ],
    ok: t("create"),
  });
  if (!out || !out.name) return;
  try {
    const made = await api.FS(out.host, { op: "share.create", to: out.name });
    loadOwnShares();
    refresh();
    fmGo(out.host, made.path);
  } catch (err) {
    toast(String(err), true);
  }
}

function entryMenu(e, x, y) {
  const list = picked();
  const one = list.length === 1;
  const tab = fm.tab;
  const other = otherTab();
  const phone = (fmDevice(fm.dev) || {}).type === "phone";
  menu(x, y, [
    one && { label: t("open"), icon: e.dir ? "folder" : "open", action: () => openEntry(e) },
    one && e.dir && { label: t("openInTab"), icon: "plus", action: () => addTab(tab.dev, e.path, true) },
    fm.dev !== SELF && { label: t("download"), icon: "download", action: () => download(list) },
    "-",
    { label: t("copy"), icon: "copy", action: () => toClip(list, false) },
    { label: t("cut"), icon: "cut", action: () => toClip(list, true) },
    one && e.dir && fm.clip && { label: t("pasteInto"), icon: "paste", action: () => paste(e.path) },
    other && other.res && other.res.path && { label: t("copyToOther"), icon: "forward", action: () => toOther(list, false) },
    other && other.res && other.res.path && { label: t("moveToOther"), icon: "move", action: () => toOther(list, true) },
    "-",
    { label: t("packZip"), icon: "archive", action: () => act(() => api.FS(tab.dev, { op: "zip", path: tab.res.search ? parentOf(e.path) : tab.res.path, paths: list.map((x) => x.path) }), t("packed")) },
    one && kindOf(e) === "archive" && { label: t("unpackHere"), icon: "folderPlus", action: () => act(() => api.FS(tab.dev, { op: "unzip", path: e.path, to: parentOf(e.path) }), t("unpacked")) },
    one && e.dir && { label: t("toBookmarks"), icon: "star", action: () => bookmark(tab.dev, e.path) },
    "-",
    one && { label: t("rename"), icon: "rename", action: () => rename(e) },
    { label: t(phone ? "deleteForever" : "toTrash"), icon: "trash", danger: true, action: () => removeEntries(list) },
    "-",
    one && { label: t("properties"), icon: "info", action: () => properties(e) },
  ]);
}

function folderMenu(x, y) {
  const tab = fm.tab;
  menu(x, y, [
    { label: t("paste"), icon: "paste", disabled: !fm.clip, action: () => paste() },
    "-",
    { label: t("newFolder"), icon: "folderPlus", action: newFolder },
    { label: t("upload"), icon: "upload", action: upload },
    "-",
    { label: t("selectAll"), icon: "check", action: selectAll },
    { label: t("searchTitle"), icon: "search", action: searchPrompt },
    { label: t("toBookmarks"), icon: "star", action: () => bookmark(tab.dev, tab.res.path) },
    { label: t("newTab"), icon: "plus", action: () => addTab(tab.dev, tab.res.path) },
    "-",
    { label: t("reload"), icon: "refresh", action: () => fmReload() },
    { label: t("properties"), icon: "info", action: () => properties({ name: baseOf(tab.res.path), path: tab.res.path, dir: true, modified: 0, size: 0 }) },
  ]);
}

function viewMenu(ev) {
  const box = ev.currentTarget.getBoundingClientRect();
  const redraw = () => {
    saveUI();
    for (const tab of shown()) inTab(tab, drawPane);
  };
  const by = (key, label) => ({
    label,
    icon: fm.sort.key === key ? "check" : "blank",
    action: () => {
      fm.sort = { key, dir: fm.sort.key === key ? -fm.sort.dir : 1 };
      redraw();
    },
  });
  menu(box.left, box.bottom + 4, [
    by("name", t("byName")),
    by("size", t("bySize")),
    by("modified", t("byDate")),
    "-",
    {
      label: t("hiddenFiles"),
      icon: fm.hidden ? "check" : "blank",
      action: () => {
        fm.hidden = !fm.hidden;
        redraw();
      },
    },
    "-",
    { label: t("searchTitle"), icon: "search", action: searchPrompt },
    { label: t("newTab"), icon: "plus", action: () => addTab(fm.dev, fm.res.path) },
    { label: t("selectAll"), icon: "check", action: selectAll },
  ]);
}

// Entry points for the rest of the interface

async function fmShow(dev, path) {
  await loadUI();
  $("view").replaceChildren(h("div", { id: "fm", class: "fm" }, h("div", { id: "fm-tabs", class: "fm-tabs", hidden: true }), h("div", { class: "fm-main" }, h("div", { id: "fm-places", class: "fm-places" }), h("div", { id: "fm-panes", class: "fm-panes" }))));
  watchSystemDrops();
  loadOwnShares();
  // Coming back, the tabs are as they were left, unless a place was asked for.
  if (fm.tabs.length && !path && fm.tabs.every((tab) => tab.res)) {
    layout();
    for (const tab of shown()) fmReload(tab);
    return;
  }
  const tab = newTab();
  fm.tabs = [tab];
  fm.panes = [0, null];
  fm.side = 0;
  fm.tab = tab;
  layout();
  if (path) {
    // Asked to show a file: open its folder and the file on top.
    try {
      const stat = await api.FS(dev, { op: "stat", path });
      if (stat.entry && !stat.entry.dir) {
        if (await fmGo(dev, parentOf(path), false, tab)) inTab(tab, () => preview(stat.entry));
        return;
      }
    } catch (err) {
      // The listing below reports it.
    }
  }
  if (!(await fmGo(dev, path || "", false, tab)) && !(await fmGo(SELF, "", false, tab)) && view.kind === "files") show({ kind: narrow.matches ? "home" : "device", id: null });
}

// fmState follows the state of the daemon: a finished transfer may have
// changed the folders on screen.
function fmState() {
  if (view.kind !== "files" || !fm.tab || !fm.res) return;
  const active = (state.transfers || []).filter((tr) => tr.state === "active").length;
  for (const tab of shown()) {
    if (!tab.res) continue;
    if (active < fm.active && !tab.res.search) fmReload(tab);
    else inTab(tab, drawStatus);
  }
  if (active >= fm.active) drawPlaces();
  fm.active = active;
}

// fmBack is the phone's Back button inside the file manager.
function fmBack() {
  const open = document.querySelector(".fm-preview, .fm-dialog-back, .fm-menu");
  if (open) open.remove();
  else if (fm.selected.size) {
    fm.selected.clear();
    syncSelection();
  } else if (fm.res && fm.res.search) fmReload();
  else if (fm.back.length) fmStep(fm.back, fm.forward);
  else if (fm.tabs.length > 1) closeTab(fm.tabs.indexOf(fm.tab));
  else return false;
  return true;
}

document.addEventListener("keydown", (e) => {
  if (typeof view === "undefined" || view.kind !== "files" || !fm.tab || !fm.res) return;
  if (document.querySelector(".fm-dialog-back, .fm-preview") || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) return;
  const list = picked();
  const ctrl = e.ctrlKey || e.metaKey;
  const entries = fmEntries();
  const move = (by) => {
    const at = entries.findIndex((x) => x.path === fm.anchor);
    const next = entries[Math.max(0, Math.min(entries.length - 1, at < 0 ? 0 : at + by))];
    if (!next) return;
    select(next, e.shiftKey ? e : null);
    const node = [...fm.root.querySelectorAll("[data-path]")].find((n) => n.dataset.path === next.path);
    if (node) node.scrollIntoView({ block: "nearest" });
  };
  // The letters are matched by key position, so they work in any layout.
  if (ctrl && e.code === "KeyA") selectAll();
  else if (ctrl && e.code === "KeyC") toClip(list, false);
  else if (ctrl && e.code === "KeyX") toClip(list, true);
  else if (ctrl && e.code === "KeyV") paste();
  else if (ctrl && e.code === "KeyT") addTab(fm.dev, fm.res.path);
  else if (ctrl && e.code === "KeyW") closeTab(fm.tabs.indexOf(fm.tab));
  else if (ctrl && e.code === "KeyL") {
    fm.pathEdit = true;
    drawBar();
  } else if (ctrl && e.code === "KeyF") {
    const filter = q(".fm-filter");
    if (filter && filter.offsetParent) filter.focus();
    else searchPrompt();
  } else if (ctrl && e.code === "KeyH") {
    fm.hidden = !fm.hidden;
    saveUI();
    for (const tab of shown()) inTab(tab, drawContent);
  } else if (e.key === "F3") toggleSplit();
  else if (e.key === "Tab" && fm.panes[1] !== null) activate(1 - fm.side);
  else if (e.key === "Delete") removeEntries(list);
  else if (e.key === "F2" && list.length === 1) rename(list[0]);
  else if (e.key === "F5") fmReload();
  else if (e.key === "Enter" && e.altKey && list.length === 1) properties(list[0]);
  else if (e.key === "Enter" && list.length === 1) openEntry(list[0]);
  else if (e.key === "Backspace" || (e.altKey && e.key === "ArrowUp")) fm.res.parent && fmGo(fm.dev, fm.res.parent);
  else if (e.altKey && e.key === "ArrowLeft") fmStep(fm.back, fm.forward);
  else if (e.altKey && e.key === "ArrowRight") fmStep(fm.forward, fm.back);
  else if (e.key === "ArrowDown" || e.key === "ArrowRight") move(1);
  else if (e.key === "ArrowUp" || e.key === "ArrowLeft") move(-1);
  else if (e.key === "Escape") {
    if (fm.res.search) return fmReload();
    fm.selected.clear();
    syncSelection();
  } else return;
  e.preventDefault();
});
