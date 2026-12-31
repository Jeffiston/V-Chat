// Text formatting in messages, in the style of WhatsApp:
//
//   *bold* (or **bold**)   _italic_   ==highlight==
//
// The markers stay in the message text, so the format needs nothing new on
// the wire (older versions show the markers as typed). This module turns
// them into nodes; it never builds HTML from message text.
//
// Rules (internal/core/format.go mirrors them for notification previews):
//   * an opening marker comes at the start, or after a character that is not
//     a letter, digit or the same marker, and is followed by a character that
//     is neither a space nor the same marker;
//   * a closing marker follows a character that is neither a space nor the
//     same marker, and comes at the end, or before a character that is not a
//     letter, digit or the same marker;
//   * the text between them is not empty and stays on one line;
//   * formats nest (*bold _and italic_*); links are never cut by markers
//     (a_b in a URL is not italic), but a whole link can be formatted.

// A link starts after anything but a letter or digit (so "_https://..." works).
const URL_RE = /(?<![\p{L}\p{N}])https?:\/\/[^\s<>"']+[^\s<>"'.,;:!?)\]*_]/giu;
const WORD = /[\p{L}\p{N}]/u;
const SPACE = /\s/u;

// Longest marker first, so ** is tried before *.
const MARKS = [
  { mark: '==', tag: 'mark' },
  { mark: '**', tag: 'strong' },
  { mark: '*', tag: 'strong' },
  { mark: '_', tag: 'em' },
];

// atomize splits text into code points, with each link as one {url} atom.
function atomize(text) {
  const atoms = [];
  let last = 0;
  for (const m of text.matchAll(URL_RE)) {
    for (const ch of text.slice(last, m.index)) atoms.push(ch);
    atoms.push({ url: m[0] });
    last = m.index + m[0].length;
  }
  for (const ch of text.slice(last)) atoms.push(ch);
  return atoms;
}

const isChar = (a) => typeof a === 'string';
const isSpace = (a) => isChar(a) && SPACE.test(a);
const isWord = (a) => isChar(a) && WORD.test(a);

function markAt(atoms, i, mark) {
  for (let k = 0; k < mark.length; k++) if (atoms[i + k] !== mark[k]) return false;
  return true;
}

function canOpen(atoms, i, mark) {
  const prev = atoms[i - 1];
  const next = atoms[i + mark.length];
  if (next === undefined || isSpace(next) || next === mark[0]) return false;
  return prev === undefined || !(isWord(prev) || prev === mark[0]);
}

function canClose(atoms, j, mark) {
  const prev = atoms[j - 1];
  const next = atoms[j + mark.length];
  if (prev === undefined || isSpace(prev) || prev === mark[0]) return false;
  return next === undefined || !(isWord(next) || next === mark[0]);
}

// Parser state for one text: the atoms, every position where each marker
// could close, and where lines end. Precomputing these keeps parsing fast
// even for long messages full of stray markers.
function prepare(text) {
  const atoms = atomize(text);
  const closers = MARKS.map(({ mark }) => {
    const out = [];
    for (let j = 1; j < atoms.length; j++) if (markAt(atoms, j, mark) && canClose(atoms, j, mark)) out.push(j);
    return out;
  });
  const lineEnd = new Array(atoms.length + 1);
  lineEnd[atoms.length] = atoms.length;
  for (let i = atoms.length - 1; i >= 0; i--) lineEnd[i] = atoms[i] === '\n' ? i : lineEnd[i + 1];
  return { atoms, closers, lineEnd };
}

// firstAtLeast returns the first value >= x in the sorted list, or -1.
function firstAtLeast(list, x) {
  let lo = 0, hi = list.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (list[mid] < x) lo = mid + 1;
    else hi = mid;
  }
  return lo < list.length ? list[lo] : -1;
}

function parseRange(p, from, to) {
  const out = [];
  let text = '';
  const flush = () => { if (text) { out.push(text); text = ''; } };
  let i = from;
  outer: while (i < to) {
    const a = p.atoms[i];
    if (!isChar(a)) {
      flush();
      out.push(a);
      i++;
      continue;
    }
    for (let k = 0; k < MARKS.length; k++) {
      const { mark, tag } = MARKS[k];
      if (!markAt(p.atoms, i, mark) || !canOpen(p.atoms, i, mark)) continue;
      const start = i + mark.length;
      const j = firstAtLeast(p.closers[k], start + 1); // something between the markers
      if (j < 0 || j + mark.length > to || j > p.lineEnd[start]) continue;
      flush();
      out.push({ tag, children: parseRange(p, start, j) });
      i = j + mark.length;
      continue outer;
    }
    text += a;
    i++;
  }
  flush();
  return out;
}

// parse returns the nodes of text: strings, {url} links and
// {tag: 'strong'|'em'|'mark', children} formats.
export function parse(text) {
  const p = prepare(String(text ?? ''));
  return parseRange(p, 0, p.atoms.length);
}

// plain returns text without formatting markers (for previews).
export function plain(text) {
  const walk = (nodes) => nodes.map((n) => (typeof n === 'string' ? n : n.url ?? walk(n.children))).join('');
  return walk(parse(text));
}

// render appends the formatted text to el, with links that open in a new window.
export function render(el, text) {
  const add = (parent, nodes) => {
    for (const n of nodes) {
      if (typeof n === 'string') {
        parent.append(n);
      } else if (n.url) {
        const a = document.createElement('a');
        a.href = n.url;
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        a.textContent = n.url;
        parent.append(a);
      } else {
        const f = document.createElement(n.tag);
        add(f, n.children);
        parent.append(f);
      }
    }
  };
  add(el, parse(text));
  return el;
}

// toHTML serializes the nodes of text, escaped (used by the tests).
export function toHTML(text) {
  const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);
  const walk = (nodes) => nodes.map((n) => {
    if (typeof n === 'string') return esc(n);
    if (n.url) return `<a href="${esc(n.url)}">${esc(n.url)}</a>`;
    return `<${n.tag}>${walk(n.children)}</${n.tag}>`;
  }).join('');
  return walk(parse(text));
}
