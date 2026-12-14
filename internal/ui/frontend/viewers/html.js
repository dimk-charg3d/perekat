// A page made by a device, in the preview.

// htmlView shows a page made by a device. It is kept in a frame without
// scripts: the page is somebody else's text.
function htmlView(html) {
  const style =
    "<style>body{margin:0;padding:28px 32px;background:#fff;color:#1b1d1f;font:15px/1.6 'Inter','Noto Sans',system-ui,sans-serif;overflow-wrap:anywhere}" +
    "h1{font-size:26px}h2{font-size:21px}h3,h4{font-size:17px}p{margin:.5em 0;min-height:.4em}" +
    "table{border-collapse:collapse;margin:1em 0;max-width:100%}td{border:1px solid #c9ced3;padding:5px 9px;vertical-align:top}td p{margin:0}" +
    "section{position:relative;margin:0 0 18px;padding:22px 24px 22px 60px;border:1px solid #dde1e5;border-radius:10px;background:#fafbfc;overflow-x:auto}" +
    "section>p:first-of-type{font-size:19px;font-weight:600}.slide-no{position:absolute;left:18px;top:22px;width:28px;height:28px;border-radius:50%;background:#1f2225;color:#fff;font:600 13px/28px sans-serif;text-align:center}</style>";
  return h("iframe", { class: "doc-frame", sandbox: "", srcdoc: "<!doctype html><meta charset=utf-8>" + style + html });
}
