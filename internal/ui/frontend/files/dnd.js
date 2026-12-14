// Dragging and dropping files: onto folders, places and devices, from
// the system's file manager, and the selection band.

// Dragging

let drag = null;

// dropOn makes node a place files can be dropped on. where says which
// folder that is, or null for none; a folder still to be found out is
// given by a device alone.
function dropOn(node, where) {
  let depth = 0;
  node.addEventListener("dragover", (ev) => {
    const dest = where();
    if (!dest || (drag && dest.dir && drag.dev === dest.dev && drag.paths.some((p) => p === dest.dir || parentOf(p) === dest.dir))) return;
    ev.preventDefault();
    ev.stopPropagation();
    ev.dataTransfer.dropEffect = !drag || drag.dev !== dest.dev || ev.ctrlKey ? "copy" : "move";
  });
  node.addEventListener("dragenter", () => {
    if (where() && ++depth === 1) node.classList.add("drop");
  });
  node.addEventListener("dragleave", () => {
    if (--depth <= 0) {
      depth = 0;
      node.classList.remove("drop");
    }
  });
  node.addEventListener("drop", async (ev) => {
    depth = 0;
    node.classList.remove("drop");
    const dest = where();
    if (!dest) return;
    ev.preventDefault();
    ev.stopPropagation();
    const moved = drag;
    drag = null;
    try {
      if (!dest.dir) {
        // Dropped on a device: its downloads folder, or failing that its home.
        const p = await api.FS(dest.dev, { op: "places" });
        const place = (p.entries || []).find((x) => x.kind === "downloads") || (p.entries || []).find((x) => x.kind === "home") || (p.shares || [])[0];
        if (!place) throw t("accessOff");
        dest.dir = place.path;
      }
      if (moved) {
        const move = moved.dev === dest.dev && !ev.ctrlKey;
        act(() => api.FSPaste(moved.dev, moved.paths, dest.dev, dest.dir, move), t("pasting"));
      } else if (api.web && ev.dataTransfer.files.length) {
        uploadFiles(dest.dev, dest.dir, ev.dataTransfer.files);
      }
    } catch (err) {
      toast(String(err), true);
    }
  });
}
document.addEventListener("dragend", () => {
  drag = null;
  document.querySelectorAll(".drop").forEach((n) => n.classList.remove("drop"));
});

// Files dropped onto the window from the system's file manager come with
// their paths; they go into the folder under the pointer.
function watchSystemDrops() {
  if (!window.runtime || !window.runtime.OnFileDrop || watchSystemDrops.on) return;
  watchSystemDrops.on = true;
  window.runtime.OnFileDrop((x, y, paths) => {
    if (view.kind !== "files" || !paths || !paths.length) return;
    const under = document.elementFromPoint(x, y);
    const pane = under && under.closest(".fm-pane");
    const tab = (pane && fm.tabs.find((tb) => tb.root === pane)) || fm.tab;
    if (!tab || !tab.res || !tab.res.path) return;
    const item = under && under.closest("[data-path]");
    const folder = item && tab.res.entries.find((e) => e.dir && e.path === item.dataset.path);
    act(() => api.FSUploadPaths(tab.dev, folder ? folder.path : tab.res.path, paths), t("pasting"));
  }, false);
}

// band selects with a rectangle drawn over the empty part of the folder.
function band(ev, content) {
  if (coarse.matches || ev.button !== 0 || ev.target.closest("[data-path], button, input")) return;
  const start = { x: ev.clientX, y: ev.clientY };
  const keep = ev.ctrlKey || ev.shiftKey ? new Set(fm.selected) : new Set();
  const tab = fm.tab;
  let box = null;
  const moveTo = (e) => {
    if (!box && Math.abs(e.clientX - start.x) + Math.abs(e.clientY - start.y) < 6) return;
    if (!box) document.body.append((box = h("div", { class: "fm-band" })));
    const r = { left: Math.min(start.x, e.clientX), top: Math.min(start.y, e.clientY), right: Math.max(start.x, e.clientX), bottom: Math.max(start.y, e.clientY) };
    Object.assign(box.style, { left: r.left + "px", top: r.top + "px", width: r.right - r.left + "px", height: r.bottom - r.top + "px" });
    tab.selected = new Set(keep);
    for (const node of content.querySelectorAll("[data-path]")) {
      const b = node.getBoundingClientRect();
      if (b.left < r.right && b.right > r.left && b.top < r.bottom && b.bottom > r.top) tab.selected.add(node.dataset.path);
    }
    inTab(tab, syncSelection);
  };
  const stop = () => {
    document.removeEventListener("pointermove", moveTo);
    document.removeEventListener("pointerup", stop);
    if (!box) return;
    box.remove();
    // The click that ends the drag must not clear what was just selected.
    content.dataset.banded = "1";
    setTimeout(() => delete content.dataset.banded, 0);
  };
  document.addEventListener("pointermove", moveTo);
  document.addEventListener("pointerup", stop);
}
