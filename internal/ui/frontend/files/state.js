// The state of the file manager: tabs, panes, sorting, remembered
// places and the small helpers that describe a path or an entry.

const SELF = "self";
const coarse = window.matchMedia("(pointer: coarse)");
// A touch pointer can appear or disappear when a tablet is rotated or a
// mouse is plugged in; the rows are drawn for the current kind, so redraw.
coarse.addEventListener("change", () => {
  if (fm.tabs.length) layout();
});

const fm = {
  tabs: [],
  // panes holds the tabs on screen, left and right; side is the one in use.
  panes: [0, null],
  side: 0,
  tab: null,
  ownShares: [],
  sort: { key: "name", dir: 1 },
  mode: "list",
  hidden: false,
  clip: null,
  active: 0,
  bookmarks: [],
  recents: [],
  loaded: false,
};

// What belongs to a tab is reached through fm as well, for the tab in use.
const TAB_KEYS = ["dev", "res", "places", "back", "forward", "selected", "anchor", "selecting", "filter", "renaming", "root", "pathEdit"];
for (const key of TAB_KEYS) {
  Object.defineProperty(fm, key, {
    get: () => (fm.tab ? fm.tab[key] : undefined),
    set: (value) => {
      if (fm.tab) fm.tab[key] = value;
    },
  });
}

const newTab = () => ({ dev: null, res: null, places: [], back: [], forward: [], selected: new Set(), anchor: null, selecting: false, filter: "", renaming: null, root: null, pathEdit: false });

// inTab runs fn as if tab were the one in use.
function inTab(tab, fn) {
  const current = fm.tab;
  fm.tab = tab;
  try {
    return fn();
  } finally {
    fm.tab = current;
  }
}

const shown = () => fm.panes.filter((i) => i !== null).map((i) => fm.tabs[i]);
const otherTab = () => {
  const i = fm.panes[1 - fm.side];
  return i === null || i === undefined ? null : fm.tabs[i];
};
const q = (selector) => (fm.root ? fm.root.querySelector(selector) : null);

const sepOf = (path) => (path.includes("\\") && !path.includes("/") ? "\\" : "/");
const joinPath = (dir, name) => dir.replace(/[\\/]+$/, "") + sepOf(dir) + name;
const extOf = (name) => (name.includes(".") ? name.slice(name.lastIndexOf(".") + 1).toLowerCase() : "");
const baseOf = (path) => path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || path;
function parentOf(path) {
  const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
  return path.slice(0, cut) || path.slice(0, cut + 1);
}

const kinds = {
  image: ["jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "avif"],
  video: ["mp4", "mkv", "webm", "mov", "avi", "m4v"],
  audio: ["mp3", "ogg", "flac", "wav", "m4a", "opus", "aac"],
  pdf: ["pdf"],
  office: ["docx", "pptx", "xlsx", "odt", "odp", "ods", "doc", "ppt", "xls", "rtf"],
  archive: ["zip", "tar", "tgz", "gz", "jar", "apk"],
  text: ["txt", "md", "log", "json", "yml", "yaml", "toml", "ini", "conf", "sh", "py", "go", "js", "ts", "jsx", "tsx", "css", "html", "xml", "c", "h", "cpp", "hpp", "rs", "java", "kt", "cs", "php", "rb", "lua", "sql", "csv", "desktop", "mk", "mod", "gradle", "bat", "ps1"],
};
// What a device may be able to picture; where it cannot, the icon stays.
const thumbable = ["jpg", "jpeg", "png", "gif", "pdf", "mp4", "mkv", "webm", "mov", "avi", "m4v"];
const typeIcons = { folder: "folder", image: "image", video: "video", audio: "audio", pdf: "pdf", office: "office", archive: "archive", text: "code", doc: "doc" };

function kindOf(e) {
  if (e.dir) return "folder";
  const ext = extOf(e.name);
  for (const [kind, list] of Object.entries(kinds)) if (list.includes(ext)) return kind;
  return "doc";
}

const placeIcons = { home: "home", desktop: "desktop", documents: "doc", downloads: "download", pictures: "image", camera: "image", music: "audio", videos: "video", root: "disk" };

function fileURL(kind, dev, path, extra) {
  const token = api.web ? "&token=" + encodeURIComponent(location.hash.slice(1)) : "";
  return "/api/fs/" + kind + "?device=" + encodeURIComponent(dev) + "&path=" + encodeURIComponent(path) + (extra || "") + token;
}

const fmDevice = (id) => (id === SELF ? { id: SELF, name: state.self.deviceName, type: state.self.deviceType, self: true } : state.devices.find((d) => d.id === id));
const fmCall = (op, path, more) => api.FS(fm.dev, { op, path, ...(more || {}) });
const iconButton = (name, title, action, extra) => h("button", { class: "icon-button" + (extra || ""), title, icon: name, onclick: action });

// What is remembered between runs.

async function loadUI() {
  if (fm.loaded) return;
  fm.loaded = true;
  try {
    const saved = JSON.parse((await api.UIState()) || "{}");
    fm.bookmarks = saved.bookmarks || [];
    fm.recents = saved.recents || [];
    if (saved.mode) fm.mode = saved.mode;
    if (saved.sort) fm.sort = saved.sort;
    fm.hidden = !!saved.hidden;
  } catch (err) {
    // Nothing remembered yet.
  }
}

function saveUI() {
  api.SaveUIState(JSON.stringify({ bookmarks: fm.bookmarks, recents: fm.recents, mode: fm.mode, sort: fm.sort, hidden: fm.hidden })).catch(() => {});
}
