// Markdown in the preview: the marks inside a line, then the block layout.

// inline lays out the marks inside a line of Markdown.
function inline(text) {
  const out = [];
  const re = /(`[^`]+`)|(\*\*[^*]+\*\*|__[^_]+__)|(\*[^*\s][^*]*\*|\b_[^_]+_\b)|(!?\[[^\]]*\]\([^)]*\))/g;
  let at = 0;
  for (const m of text.matchAll(re)) {
    if (m.index > at) out.push(text.slice(at, m.index));
    if (m[1]) out.push(h("code", {}, m[1].slice(1, -1)));
    else if (m[2]) out.push(h("b", {}, ...inline(m[2].slice(2, -2))));
    else if (m[3]) out.push(h("i", {}, ...inline(m[3].slice(1, -1))));
    else {
      const label = m[4].slice(m[4].indexOf("[") + 1, m[4].indexOf("]("));
      const target = m[4].slice(m[4].indexOf("](") + 2, -1);
      out.push(m[4].startsWith("!") ? h("span", { class: "md-link" }, "[" + label + "]") : h("span", { class: "md-link", title: target }, label));
    }
    at = m.index + m[0].length;
  }
  out.push(text.slice(at));
  return out;
}

// markdownView lays out a Markdown document.
function markdownView(text) {
  const root = h("div", { class: "md" });
  const lines = text.replace(/\r/g, "").split("\n");
  let para = [];
  let list = null;
  const flush = () => {
    if (para.length) root.append(h("p", {}, ...inline(para.join(" "))));
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    // Markup written straight into the document is dropped: its text stays.
    const line = lines[i].startsWith("```") ? lines[i] : lines[i].replace(/<\/?[a-zA-Z][^>]*>/g, "");
    if (line !== lines[i] && !line.trim()) continue;
    const item = line.match(/^\s*(?:[-*+]|\d+[.)])\s+(.*)$/);
    if (!item) list = null;
    if (line.startsWith("```")) {
      flush();
      const body = [];
      for (i++; i < lines.length && !lines[i].startsWith("```"); i++) body.push(lines[i]);
      root.append(codeView(body.join("\n"), line.slice(3).trim() || "code"));
    } else if (/^#{1,6}\s/.test(line)) {
      flush();
      const level = line.match(/^#+/)[0].length;
      root.append(h("h" + Math.min(level + 1, 6), { class: "md-h" + level }, ...inline(line.slice(level).trim())));
    } else if (/^\s*([-*_])\s*\1\s*\1[\s\-*_]*$/.test(line)) {
      flush();
      root.append(h("hr", {}));
    } else if (item) {
      flush();
      if (!list) root.append((list = h(/^\s*\d/.test(line) ? "ol" : "ul", {})));
      const box = item[1].match(/^\[( |x|X)\]\s+(.*)$/);
      list.append(h("li", { class: box ? "md-task" + (box[1] === " " ? "" : " done") : "" }, ...inline(box ? box[2] : item[1])));
    } else if (line.startsWith(">")) {
      flush();
      root.append(h("blockquote", {}, ...inline(line.replace(/^>\s?/, ""))));
    } else if (line.includes("|") && i + 1 < lines.length && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(lines[i + 1])) {
      flush();
      const cells = (row) =>
        row
          .trim()
          .replace(/^\||\|$/g, "")
          .split("|")
          .map((c) => c.trim());
      const table = h("table", {}, h("tr", {}, ...cells(line).map((c) => h("th", {}, ...inline(c)))));
      for (i += 2; i < lines.length && lines[i].includes("|"); i++) table.append(h("tr", {}, ...cells(lines[i]).map((c) => h("td", {}, ...inline(c)))));
      i--;
      root.append(table);
    } else if (!line.trim()) flush();
    else para.push(line.trim());
  }
  flush();
  return root;
}
