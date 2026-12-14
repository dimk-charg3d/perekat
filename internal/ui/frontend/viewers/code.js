// Source code in the preview: numbered lines, long lines scroll sideways.

const KEYWORDS = new Set(
  (
    "if else for while return function func def class import from package const let var type struct interface switch case break continue default try catch finally " +
    "throw new delete in of is not and or async await yield public private protected static void int string bool true false null nil None True False self this super " +
    "extends implements enum match fn use mod pub impl trait go defer chan map range select with as lambda pass raise except elif do then fi done echo export local"
  ).split(" "),
);
const HASH_COMMENTS = ["py", "sh", "yml", "yaml", "toml", "ini", "conf", "rb", "desktop", "mk"];
const PLAIN_TEXT = ["txt", "log", "csv", ""];

// codeView shows source code: numbered lines, long lines scroll sideways.
function codeView(text, ext) {
  const code = h("pre", { class: "code-text" });
  const lines = text.split("\n").length;
  if (PLAIN_TEXT.includes(ext)) {
    return h("pre", { class: "plain-text" }, text);
  }
  const re = HASH_COMMENTS.includes(ext)
    ? /(#[^\n]*)|("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*')|(\b\d[\w.]*\b)|(\b[A-Za-z_]\w*\b)/g
    : /(\/\*[\s\S]*?\*\/|\/\/[^\n]*)|("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|`[^`]*`)|(\b\d[\w.]*\b)|(\b[A-Za-z_]\w*\b)/g;
  let at = 0;
  for (const m of text.matchAll(re)) {
    const kind = m[1] ? "c" : m[2] ? "s" : m[3] ? "n" : KEYWORDS.has(m[4]) ? "k" : "";
    if (!kind) continue;
    if (m.index > at) code.append(text.slice(at, m.index));
    code.append(h("span", { class: "tok-" + kind }, m[0]));
    at = m.index + m[0].length;
  }
  code.append(text.slice(at));
  const gutter = h("pre", { class: "code-gutter" }, Array.from({ length: lines }, (_, i) => i + 1).join("\n"));
  return h("div", { class: "code-view" }, gutter, code);
}
