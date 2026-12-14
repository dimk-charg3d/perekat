// PDFs in the preview, drawn with pdf.js.

let pdfLoading = null;
function loadPdfJs() {
  if (!pdfLoading) {
    pdfLoading = new Promise((resolve, reject) => {
      const script = h("script", { src: "vendor/pdf.min.js" });
      script.addEventListener("load", () => {
        window.pdfjsLib.GlobalWorkerOptions.workerSrc = "vendor/pdf.worker.min.js";
        resolve(window.pdfjsLib);
      });
      script.addEventListener("error", () => reject(new Error("pdf.js")));
      document.head.append(script);
    });
  }
  return pdfLoading;
}

// pdfView draws a PDF page by page; a page is drawn when it scrolls into
// sight, so a long document opens as fast as a short one.
function pdfView(url, onInfo) {
  const root = h("div", { class: "pdf" }, h("p", { class: "muted pdf-wait" }, t("loading")));
  (async () => {
    const lib = await loadPdfJs();
    // The window serves files whole; a browser can fetch them piece by piece.
    const doc = await lib.getDocument({ url, disableRange: !api.web, disableStream: !api.web, disableAutoFetch: api.web }).promise;
    root.replaceChildren();
    const width = Math.min(root.clientWidth || 800, 1100);
    const ratio = Math.min(window.devicePixelRatio || 1, 2);
    const drawn = new Set();
    const watcher = new IntersectionObserver(
      (seen) => {
        for (const s of seen) {
          const n = Number(s.target.dataset.page);
          if (!s.isIntersecting || drawn.has(n)) continue;
          drawn.add(n);
          doc.getPage(n).then((page) => {
            const view = page.getViewport({ scale: (width / page.getViewport({ scale: 1 }).width) * ratio });
            const canvas = h("canvas", { width: Math.floor(view.width), height: Math.floor(view.height) });
            s.target.replaceChildren(canvas);
            s.target.style.aspectRatio = "";
            page.render({ canvasContext: canvas.getContext("2d"), viewport: view });
          });
        }
      },
      { root: root.parentElement, rootMargin: "600px 0px" },
    );
    const first = await doc.getPage(1);
    const size = first.getViewport({ scale: 1 });
    for (let n = 1; n <= doc.numPages; n++) {
      const holder = h("div", { class: "pdf-page", "data-page": n });
      holder.style.width = width + "px";
      holder.style.aspectRatio = size.width + " / " + size.height;
      root.append(holder);
      watcher.observe(holder);
    }
    if (onInfo) onInfo(t("pages", doc.numPages));
  })().catch((err) => root.replaceChildren(h("p", { class: "bad" }, t("previewFailed") + " " + String(err && err.message ? err.message : err))));
  return root;
}
