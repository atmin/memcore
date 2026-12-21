// The lines of the code of the page of the wiki. Prism splits a text into tokens, and these functions split the
// tokens into lines of runs, and the lines into elements. They touch no DOM: wiki.js passes its factory of elements
// and Prism, and node --test passes fakes. Each run enters the page as text, never as HTML.

// The limits of the highlighting. Prism runs on a text of at most MAX_BYTES bytes of UTF-8 and MAX_LINES lines. A
// text counts one line, plus one for each line feed.
export const MAX_BYTES = 262144;
export const MAX_LINES = 10000;

// The grammar of each extension of a path, by the names of the bundle of Prism.
const EXTENSIONS = {
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  go: "go",
  py: "python",
  js: "javascript",
  mjs: "javascript",
  ts: "typescript",
  json: "json",
  yaml: "yaml",
  yml: "yaml",
  toml: "toml",
  sql: "sql",
  css: "css",
  html: "markup",
  xml: "markup",
  svg: "markup",
  diff: "diff",
  patch: "diff",
  rs: "rust",
  md: "markdown",
};

// The grammar of each program of a shebang.
const SHEBANGS = {
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  python: "python",
  python3: "python",
  node: "javascript",
};

// SHEBANG_CHARS is the count of characters of the first line that languageOf reads.
const SHEBANG_CHARS = 256;

// languageOf returns the grammar of the document at path with the text: by the extension of its name, or with no
// known extension, by a shebang on its first line, also after /usr/bin/env. It returns "" for any other document.
export function languageOf(path, text) {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const dot = name.lastIndexOf(".");
  if (dot > 0) {
    const ext = name.slice(dot + 1).toLowerCase();
    if (Object.hasOwn(EXTENSIONS, ext)) return EXTENSIONS[ext];
  }
  if (!text.startsWith("#!")) return "";
  // A shebang is short, so only the first SHEBANG_CHARS characters of the first line count.
  const end = text.indexOf("\n");
  const line = text.slice(2, Math.min(end < 0 ? text.length : end, SHEBANG_CHARS));
  const words = line.trim().split(/\s+/, 2);
  let program = words[0].slice(words[0].lastIndexOf("/") + 1);
  if (program === "env") program = words[1] || "";
  return Object.hasOwn(SHEBANGS, program) ? SHEBANGS[program] : "";
}

// fenceLanguage returns the language of the info string of a fence of Markdown: its first word, in lower case.
export function fenceLanguage(info) {
  return (info || "").trim().split(/\s+/, 1)[0].toLowerCase();
}

// fits measures text against the limits: { lines, linesFit, bytesFit }. It counts the line feeds in one scan, with
// no array. It encodes the text only when its length could fit, since each UTF-16 unit takes one byte or more.
export function fits(text) {
  let lines = 1;
  for (let i = text.indexOf("\n"); i >= 0; i = text.indexOf("\n", i + 1)) lines++;
  const bytesFit = text.length <= MAX_BYTES && new TextEncoder().encode(text).byteLength <= MAX_BYTES;
  return { lines, linesFit: lines <= MAX_LINES, bytesFit };
}

// grammarOf returns the grammar of Prism for language, or null. A grammar counts only when it is an own property of
// prism.languages and an object, so a name such as constructor or extend gives none.
function grammarOf(prism, language) {
  if (!prism || !prism.languages || !language || !Object.hasOwn(prism.languages, language)) return null;
  const grammar = prism.languages[language];
  return grammar !== null && typeof grammar === "object" ? grammar : null;
}

// highlightLines returns the lines of text in language, each a list of runs { text, classes }. It is the one
// function that runs Prism. Over MAX_LINES, or over the lines that limit allows, it returns null, and the text shows
// as one text node. Over MAX_BYTES, or with no grammar, it returns plain lines. It checks the lines before any split
// or call of Prism.
export function highlightLines(text, language, prism, limit = MAX_LINES) {
  const f = fits(text);
  if (!f.linesFit || f.lines > limit) return null;
  const grammar = f.bytesFit ? grammarOf(prism, language) : null;
  return grammar ? tokenLines(prism.tokenize(text, grammar)) : tokenLines([text]);
}

// A class of a token: a type or an alias of Prism, which becomes t-<name>.
const NAME = /^[a-z0-9-]+$/;

// tokenLines splits the tokens of Prism into lines of runs { text, classes }, at each line feed. A token is a string,
// or { type, content, alias }, whose content is a string, a token or a list of them, and whose alias is a string or
// a list. The classes of a run are t-<type> and t-<alias> of each token around it, the outer first. A name outside
// [a-z0-9-] drops. The last line stays, also when it is empty.
export function tokenLines(tokens) {
  const lines = [[]];
  const walk = (node, classes) => {
    if (typeof node === "string") {
      let start = 0;
      for (let i = node.indexOf("\n"); ; i = node.indexOf("\n", start)) {
        const part = i < 0 ? node.slice(start) : node.slice(start, i);
        if (part) lines[lines.length - 1].push({ text: part, classes });
        if (i < 0) return;
        lines.push([]);
        start = i + 1;
      }
    }
    if (Array.isArray(node)) {
      for (const n of node) walk(n, classes);
      return;
    }
    if (node === null || typeof node !== "object") return;
    const names = [node.type, ...(Array.isArray(node.alias) ? node.alias : [node.alias])];
    const inner = classes.slice();
    for (const name of names) {
      if (typeof name === "string" && NAME.test(name) && !inner.includes("t-" + name)) inner.push("t-" + name);
    }
    walk(node.content, inner);
  };
  walk(tokens, []);
  return lines;
}

// renderLines returns one span.line for each line, built by make, the factory of elements. Each line but the last
// ends with its line feed, so the text of the lines joins back into the text. With numbered, line n has the id
// L<n>, and starts with an empty link a.ln to #L<n>, whose number CSS draws from data-line, outside the text. A line
// passes its children to make as one list, since a line of many tokens would pass too many arguments.
export function renderLines(make, lines, numbered) {
  return lines.map((runs, i) => {
    const n = String(i + 1);
    const kids = numbered ? [make("a", { class: "ln gr-link", href: "#L" + n, "aria-hidden": "true", tabindex: "-1", "data-line": n })] : [];
    for (const run of runs) kids.push(run.classes.length ? make("span", { class: run.classes.join(" ") }, run.text) : run.text);
    if (i < lines.length - 1) kids.push("\n");
    return make("span", numbered ? { class: "line", id: "L" + n } : { class: "line" }, kids);
  });
}

// renderFence returns the children of the code of one fence, and the count of line spans that it used. remaining is
// the count of line spans that the article may still use. A fence over MAX_LINES or over remaining gives its whole
// text as one text node, and uses none.
export function renderFence(make, text, language, prism, remaining) {
  const lines = highlightLines(text, language, prism, remaining);
  if (lines === null) return { nodes: [text], used: 0 };
  return { nodes: renderLines(make, lines, false), used: lines.length };
}
