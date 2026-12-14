// An archive in the preview: what is inside it, as a flat sorted list.

// archiveView lists what is inside an archive.
function archiveView(res) {
  const entries = res.entries.slice().sort((a, b) => a.path.localeCompare(b.path));
  const total = entries.reduce((sum, e) => sum + (e.dir ? 0 : e.size), 0);
  return h(
    "div",
    { class: "archive" },
    h("p", { class: "muted small" }, t("archiveInfo", entries.filter((e) => !e.dir).length, formatSize(total)) + (res.truncated ? " " + t("archiveMore") : "")),
    ...entries.map((e) => {
      const depth = e.name.split("/").length - 1;
      const row = h("div", { class: "archive-row" }, h("span", { class: "fm-icon " + (e.dir ? "folder" : ""), icon: e.dir ? "folder" : "doc" }), h("span", { class: "fm-name" }, e.name.split("/").pop()), h("span", { class: "fm-meta" }, e.dir ? "" : formatSize(e.size)));
      row.style.paddingLeft = 10 + Math.min(depth, 8) * 18 + "px";
      return row;
    }),
  );
}
