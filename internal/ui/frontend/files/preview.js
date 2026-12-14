// The preview of a file: pictures, sound, video, documents and text.

// Preview

function preview(e) {
  const kind = kindOf(e);
  const ext = extOf(e.name);
  const url = fileURL("raw", fm.dev, e.path);
  const note = h("span", { class: "fm-preview-note" });
  const wait = (label) => h("div", { class: "fm-preview-wait" }, h("div", { class: "pulse" }), h("p", { class: "muted" }, label));
  const failed = (err) => h("p", { class: "bad" }, t("previewFailed") + " " + String(err));
  const holder = h("div", { class: "fm-preview-body kind-" + kind, onclick: (ev) => ev.target === ev.currentTarget && close() });
  const put = (node) => document.body.contains(holder) && holder.replaceChildren(node);

  if (kind === "image") holder.append(h("img", { src: url, alt: "" }));
  else if (kind === "video") holder.append(h("video", { src: url, controls: true, autoplay: true }));
  else if (kind === "audio") holder.append(h("audio", { src: url, controls: true, autoplay: true }));
  else if (kind === "pdf") holder.append(pdfView(url, (info) => (note.textContent = info)));
  else if (kind === "archive") {
    holder.append(wait(t("loading")));
    api
      .FS(fm.dev, { op: "archive", path: e.path })
      .then((res) => put(archiveView(res)))
      .catch((err) => put(failed(err)));
  } else if (kind === "office") {
    holder.append(wait(t("converting")));
    api
      .FSPreview(fm.dev, e.path)
      .then((p) => {
        if (p.kind === "pdf") return put(pdfView(fileURL("raw", p.device, p.path), (info) => (note.textContent = info)));
        note.textContent = t("plainView");
        put(htmlView(p.html));
      })
      .catch((err) => put(failed(err)));
  } else {
    holder.append(wait(t("loading")));
    fetch(url, { headers: { Range: "bytes=0-524287" } })
      .then((r) => (r.ok ? r.text() : Promise.reject(r.statusText)))
      .then((text) => {
        if (e.size > 524288) note.textContent = t("textCut");
        put(ext === "md" ? markdownView(text) : codeView(text, ext));
      })
      .catch((err) => put(failed(err)));
  }

  const images = fmEntries().filter((x) => kindOf(x) === "image");
  const step = (by) => {
    const next = images[images.findIndex((x) => x.path === e.path) + by];
    if (next) preview(next);
  };
  const close = () => node.remove();
  const node = h(
    "div",
    {
      class: "fm-preview",
      tabindex: "-1",
      onkeydown: (ev) => {
        if (ev.key === "Escape") close();
        if (kind === "image" && ev.key === "ArrowRight") step(1);
        if (kind === "image" && ev.key === "ArrowLeft") step(-1);
        ev.stopPropagation();
      },
    },
    h(
      "div",
      { class: "fm-preview-bar" },
      h("span", { class: "fm-preview-name" }, e.name),
      note,
      kind === "image" && images.length > 1 ? iconButton("back", t("previous"), () => step(-1)) : null,
      kind === "image" && images.length > 1 ? iconButton("forward", t("next"), () => step(1)) : null,
      fm.dev !== SELF ? iconButton("download", t("download"), () => download([e])) : null,
      !api.web ? iconButton("open", t("openExternal"), () => act(() => api.FSOpen(fm.dev, e.path))) : null,
      iconButton("close", t("close"), close),
    ),
    holder,
  );
  document.querySelectorAll(".fm-preview").forEach((n) => n.remove());
  document.body.append(node);
  node.focus();
}
