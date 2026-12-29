// What the window needs of CodeMirror and marked, as one file without other
// files. `task editor` makes ../frontend/vendor/editor.js of it.
import { closeBrackets, closeBracketsKeymap } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { css } from "@codemirror/lang-css";
import { go } from "@codemirror/lang-go";
import { html } from "@codemirror/lang-html";
import { javascript } from "@codemirror/lang-javascript";
import { json } from "@codemirror/lang-json";
import { markdown, markdownLanguage } from "@codemirror/lang-markdown";
import { python } from "@codemirror/lang-python";
import { yaml } from "@codemirror/lang-yaml";
import { bracketMatching, HighlightStyle, indentOnInput, indentUnit, StreamLanguage, syntaxHighlighting } from "@codemirror/language";
import { c, cpp, csharp, java, kotlin, scala } from "@codemirror/legacy-modes/mode/clike";
import { diff } from "@codemirror/legacy-modes/mode/diff";
import { dockerFile } from "@codemirror/legacy-modes/mode/dockerfile";
import { lua } from "@codemirror/legacy-modes/mode/lua";
import { nginx } from "@codemirror/legacy-modes/mode/nginx";
import { perl } from "@codemirror/legacy-modes/mode/perl";
import { powerShell } from "@codemirror/legacy-modes/mode/powershell";
import { properties } from "@codemirror/legacy-modes/mode/properties";
import { protobuf } from "@codemirror/legacy-modes/mode/protobuf";
import { ruby } from "@codemirror/legacy-modes/mode/ruby";
import { rust } from "@codemirror/legacy-modes/mode/rust";
import { shell } from "@codemirror/legacy-modes/mode/shell";
import { standardSQL } from "@codemirror/legacy-modes/mode/sql";
import { swift } from "@codemirror/legacy-modes/mode/swift";
import { toml } from "@codemirror/legacy-modes/mode/toml";
import { xml } from "@codemirror/legacy-modes/mode/xml";
import { highlightSelectionMatches, openSearchPanel, search, searchKeymap } from "@codemirror/search";
import { Compartment, EditorState } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { highlightCode, tags as t } from "@lezer/highlight";
import { marked } from "marked";
import { StyleModule } from "style-mod";

const old = (mode) => () => StreamLanguage.define(mode);
const languages = [
  [/^(m?js|cjs|jsx|javascript)$/, () => javascript({ jsx: true })],
  [/^([mc]?ts|typescript)$/, () => javascript({ typescript: true })],
  [/^tsx$/, () => javascript({ typescript: true, jsx: true })],
  [/^(html?|vue|svelte)$/, () => html()],
  [/^(css|scss|less)$/, () => css()],
  [/^(json|jsonc|json5|webmanifest)$/, () => json()],
  [/^(md|markdown|mdx)$/, () => markdown({ base: markdownLanguage, codeLanguages: (name) => language(name)?.language })],
  [/^(ya?ml)$/, () => yaml()],
  [/^(py|pyi|python)$/, () => python()],
  [/^(go|golang)$/, () => go()],
  [/^(sh|bash|zsh|fish|shell|console|envrc|bashrc|zshrc|profile)$/, old(shell)],
  [/^(dockerfile|containerfile)$/, old(dockerFile)],
  [/^(rs|rust)$/, old(rust)],
  [/^(toml|lock)$/, old(toml)],
  [/^(ini|conf|cfg|env|properties|editorconfig|gitconfig|service)$/, old(properties)],
  [/^(rb|ruby|gemfile|rakefile)$/, old(ruby)],
  [/^(sql)$/, old(standardSQL)],
  [/^(xml|svg|plist|xsd|xsl)$/, old(xml)],
  [/^(diff|patch)$/, old(diff)],
  [/^(c|h|m)$/, old(c)],
  [/^(cc|cpp|cxx|hpp|hh|mm|c\+\+)$/, old(cpp)],
  [/^(cs|csharp)$/, old(csharp)],
  [/^(java)$/, old(java)],
  [/^(kts?|kotlin)$/, old(kotlin)],
  [/^(scala|sbt)$/, old(scala)],
  [/^(swift)$/, old(swift)],
  [/^(proto|protobuf)$/, old(protobuf)],
  [/^(lua)$/, old(lua)],
  [/^(pl|pm|perl)$/, old(perl)],
  [/^(ps1|powershell)$/, old(powerShell)],
  [/^(nginx)$/, old(nginx)],
];

const made = new Map();
// language finds one by its name, or by the end or the whole of a file name.
function language(name) {
  const file = name.toLowerCase().split("/").pop();
  for (const key of [file, file.split(".").pop(), file.split(".")[0]]) {
    const i = languages.findIndex(([names]) => names.test(key));
    if (i < 0) continue;
    if (!made.has(i)) made.set(i, languages[i][1]());
    const got = made.get(i);
    return got.language ? got : { language: got, extension: got };
  }
  return null;
}

const colors = HighlightStyle.define([
  { tag: [t.keyword, t.modifier, t.controlKeyword, t.operatorKeyword], color: "#c9a0f0" },
  { tag: [t.string, t.special(t.string), t.regexp, t.inserted], color: "#9fd08a" },
  { tag: [t.number, t.bool, t.null, t.atom], color: "#e0b06c" },
  { tag: [t.comment, t.meta, t.docComment], color: "#8390a0", fontStyle: "italic" },
  { tag: [t.function(t.variableName), t.function(t.propertyName), t.definition(t.function(t.variableName))], color: "#7fb6f0" },
  { tag: [t.typeName, t.className, t.namespace, t.tagName], color: "#6cc9b8" },
  { tag: [t.propertyName, t.attributeName], color: "#a8c7ea" },
  { tag: [t.deleted, t.invalid], color: "#f08a7b" },
  { tag: t.heading, color: "#7fb6f0", fontWeight: "600" },
  { tag: t.strong, fontWeight: "600" },
  { tag: t.emphasis, fontStyle: "italic" },
  { tag: [t.link, t.url], color: "#58b8a7" },
  { tag: t.monospace, color: "#e0b06c" },
]);

const look = EditorView.theme({
  "&": { height: "100%", backgroundColor: "transparent", color: "var(--text)", fontSize: "12px" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "Menlo, monospace", lineHeight: "1.55" },
  ".cm-content": { caretColor: "var(--accent)", padding: "8px 0 40vh" },
  ".cm-cursor": { borderLeftColor: "var(--accent)", borderLeftWidth: "2px" },
  ".cm-gutters": { backgroundColor: "transparent", color: "#6b7584", border: "0", paddingLeft: "8px" },
  ".cm-activeLine": { backgroundColor: "#ffffff08" },
  ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--text)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { backgroundColor: "#39525a" },
  ".cm-selectionMatch": { backgroundColor: "#39525a80" },
  ".cm-searchMatch": { backgroundColor: "#e0b04c44" },
  ".cm-searchMatch-selected": { backgroundColor: "#e0b04c99" },
  ".cm-matchingBracket": { backgroundColor: "#58b8a733", outline: "0" },
  ".cm-panels": { backgroundColor: "var(--panel)", color: "var(--text)", borderBottom: "1px solid var(--line)" },
  ".cm-panel.cm-search": { padding: "6px 28px 6px 10px", fontFamily: "-apple-system, sans-serif", fontSize: "12px" },
  ".cm-panel.cm-search label": { display: "inline-flex", alignItems: "center", gap: "4px", fontSize: "12px" },
  ".cm-textfield": { width: "180px !important", display: "inline-block", fontSize: "12px" },
  ".cm-button": { backgroundImage: "none", backgroundColor: "var(--raised)", border: "1px solid var(--line)", borderRadius: "6px", color: "var(--text)" },
}, { dark: true });

// editor puts one in box. changed is called after each change, and save for ⌘S.
export function editor(box, { name, text, readOnly = false, changed = () => {}, save = () => {} }) {
  const lang = language(name);
  const prose = /\.(md|markdown|mdx|txt)$/i.test(name);
  const locked = new Compartment();
  const extensions = [
    lineNumbers(), highlightActiveLineGutter(), highlightSpecialChars(), history(), drawSelection(), indentOnInput(), bracketMatching(),
    closeBrackets(), highlightActiveLine(), highlightSelectionMatches(), search({ top: true }), syntaxHighlighting(colors), look,
    indentUnit.of(/^\t/m.test(text) || /\.go$|makefile$/i.test(name) ? "\t" : /^ {4}\S/m.test(text) && !/^ {2}\S/m.test(text) ? "    " : "  "),
    EditorState.tabSize.of(4), EditorState.lineSeparator.of("\n"), // else other line ends would change
    keymap.of([{ key: "Mod-s", preventDefault: true, run: () => { save(); return true; } }, ...closeBracketsKeymap, ...searchKeymap, ...historyKeymap, ...defaultKeymap, indentWithTab]),
    EditorView.contentAttributes.of({ "aria-label": name, spellcheck: "false", autocorrect: "off", autocapitalize: "off" }),
    EditorView.updateListener.of((u) => { if (u.docChanged) changed(); }),
    locked.of(EditorState.readOnly.of(readOnly)),
    ...(lang ? [lang.extension ?? lang] : []), ...(prose ? [EditorView.lineWrapping] : []),
  ];
  const view = new EditorView({ parent: box, state: EditorState.create({ doc: text, extensions }) });
  return {
    get text() { return view.state.sliceDoc(); },
    // The new text of a file that changed on the disk. The place in it stays.
    set text(next) {
      const now = view.state.sliceDoc();
      if (now === next) return;
      let from = 0;
      while (from < Math.min(now.length, next.length) && now[from] === next[from]) from++;
      let end = 0;
      while (end < Math.min(now.length, next.length) - from && now.at(-1 - end) === next.at(-1 - end)) end++;
      view.dispatch({ changes: { from, to: now.length - end, insert: next.slice(from, next.length - end) } });
    },
    focus: () => view.focus(),
    find: () => openSearchPanel(view),
    measure: () => view.requestMeasure(),
    end: () => view.destroy(),
  };
}

// colored adds code to an element, in the colors of a language if it knows it.
export function colored(element, code, name) {
  StyleModule.mount(document, colors.module);
  const lang = name && code.length < 200000 ? language(name)?.language : null;
  if (!lang) { element.append(code); return; }
  highlightCode(code, lang.parser.parse(code), colors, (text, classes) => {
    if (!classes) { element.append(text); return; }
    const span = document.createElement("span");
    span.className = classes;
    span.textContent = text;
    element.append(span);
  }, () => element.append("\n"));
}
// toHTML is not safe to show: see markdown.js.
export const toHTML = (text) => marked.parse(text, { gfm: true, async: false });
