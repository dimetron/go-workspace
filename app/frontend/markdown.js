// Markdown as elements of the page. It may come from anyone, and this page can
// use the whole app. So nothing of its HTML is used as it is: each element is
// made again, if it is one of these, with the few attributes that are safe.

const kept = new Set(("a abbr b blockquote br center code dd del details div dl dt em h1 h2 h3 h4 h5 h6 hr i img input ins kbd li mark ol p pre "
  + "q s samp small span strike strong sub summary sup table tbody td tfoot th thead tr tt u ul").split(" "));
const dropped = new Set("audio base button embed form head iframe link math meta noscript object script select source style svg template textarea title video".split(" "));

// render returns a fragment. link gets the address of a link that was clicked,
// and image that of a picture of the project, and returns its data.
export function render(text, { toHTML, colored, link, image }) {
  const out = document.createDocumentFragment();
  const front = /^---\r?\n([\s\S]*?)\r?\n---(\r?\n|$)/.exec(text);
  if (front) {
    const pre = document.createElement("pre");
    pre.append(document.createElement("code"));
    colored(pre.firstChild, front[1], "yaml");
    out.append(pre);
    text = text.slice(front[0].length);
  }
  const slugs = new Map();
  const copy = (from, to) => {
    for (const node of from.childNodes) {
      if (node.nodeType === Node.TEXT_NODE) { to.append(node.data); continue; }
      if (node.nodeType !== Node.ELEMENT_NODE) continue;
      const name = node.localName;
      if (dropped.has(name)) continue;
      if (!kept.has(name)) { copy(node, to); continue; }
      const e = document.createElement(name);
      const get = (attribute) => node.getAttribute(attribute) ?? "";
      if (/^(left|center|right)$/i.test(get("align"))) e.style.textAlign = get("align").toLowerCase();
      if (get("title")) e.title = get("title");
      for (const a of ["colspan", "rowspan", "start"]) if (/^\d{1,4}$/.test(get(a))) e.setAttribute(a, get(a));
      if (name === "details" && node.hasAttribute("open")) e.open = true;
      if (name === "input") {
        if (get("type") !== "checkbox") continue;
        e.type = "checkbox";
        e.checked = node.hasAttribute("checked");
        e.disabled = true;
      }
      if (name === "img") { picture(e, get("src"), get("alt"), get, to); continue; }
      if (name === "pre" && node.firstElementChild?.localName === "code") {
        const code = document.createElement("code");
        colored(code, node.textContent.replace(/\n$/, ""), /language-(\S+)/.exec(node.firstElementChild.className)?.[1]);
        e.append(code);
        to.append(e);
        continue;
      }
      copy(node, e);
      if (/^h[1-6]$/.test(name)) {
        const slug = e.textContent.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, "").replace(/\s/g, "-");
        const n = slugs.get(slug) ?? 0;
        slugs.set(slug, n + 1);
        e.dataset.slug = n ? `${slug}-${n}` : slug;
      }
      if (name === "a" && get("href")) {
        const href = get("href");
        e.setAttribute("role", "link");
        e.tabIndex = 0;
        e.title ||= href;
        const go = (event) => { event.preventDefault(); link(href); };
        e.onclick = go;
        e.onkeydown = (event) => { if (event.key === "Enter") go(event); };
      }
      to.append(e);
    }
  };
  // A picture from the web would tell its server who reads this, so only the
  // text of it is shown.
  const picture = (img, src, alt, get, to) => {
    if (/^data:image\/(png|jpeg|gif|webp|svg\+xml)[;,]/i.test(src)) img.src = src;
    else if (/^[a-z][a-z0-9+.-]*:|^\/\//i.test(src) || !src) {
      const span = document.createElement("span");
      span.className = "picture";
      span.textContent = alt || "Picture";
      span.title = src;
      to.append(span);
      return;
    } else image(src).then((url) => { img.src = url; }, () => { img.replaceWith(alt || src); });
    img.alt = alt;
    for (const a of ["width", "height"]) if (/^\d{1,4}(px|%)?$/.test(get(a))) img.setAttribute(a, get(a));
    to.append(img);
  };
  copy(new DOMParser().parseFromString(toHTML(text), "text/html").body, out);
  return out;
}
