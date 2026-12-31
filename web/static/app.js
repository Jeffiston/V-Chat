// V-Chat web UI. Talks to the local agent over REST + Server-Sent Events.
// All user-provided text is inserted with textContent (never innerHTML).

import { render as renderFormatted, plain as plainText } from './format.js';

const $ = (sel, root = document) => root.querySelector(sel);

function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (v === true) el.setAttribute(k, '');
    else el.setAttribute(k, v);
  }
  for (const c of children.flat()) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : String(c));
  }
  return el;
}

function svg(path, cls, title) {
  const NS = 'http://www.w3.org/2000/svg';
  const s = document.createElementNS(NS, 'svg');
  s.setAttribute('viewBox', '0 0 24 24');
  if (cls) s.setAttribute('class', cls);
  if (title) {
    const t = document.createElementNS(NS, 'title');
    t.textContent = title;
    s.append(t);
  }
  const p = document.createElementNS(NS, 'path');
  p.setAttribute('d', path);
  s.append(p);
  return s;
}

const ICON = {
  tick: 'M9 16.2 4.8 12l-1.4 1.4L9 19 21 7l-1.4-1.4z',
  ticks: 'M18 7l-1.4-1.4-6.3 6.3 1.4 1.4L18 7Zm4.2-1.4L11.7 16.2 7.5 12l-1.4 1.4 5.6 5.6 12-12-1.5-1.4ZM.4 13.4 6 19l1.4-1.4L1.8 12 .4 13.4Z',
  smile: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Zm0 18a8 8 0 1 1 0-16 8 8 0 0 1 0 16Zm-3.5-9a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3Zm7 0a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3ZM12 17.5a5.5 5.5 0 0 0 5.1-3.5H6.9a5.5 5.5 0 0 0 5.1 3.5Z',
  reply: 'M10 9V5l-7 7 7 7v-4.1c5 0 8.5 1.6 11 5.1-1-5-4-10-11-11Z',
  forward: 'M14 9V5l7 7-7 7v-4.1c-5 0-8.5 1.6-11 5.1 1-5 4-10 11-11Z',
  edit: 'M3 17.3V21h3.8l11-11.1-3.7-3.7L3 17.3ZM20.7 7a1 1 0 0 0 0-1.4l-2.3-2.3a1 1 0 0 0-1.4 0l-1.8 1.8 3.7 3.7L20.7 7Z',
  trash: 'M6 19a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2V7H6v12ZM19 4h-3.5l-1-1h-5l-1 1H5v2h14V4Z',
  info: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Zm1 15h-2v-6h2v6Zm0-8h-2V7h2v2Z',
  pin: 'M16 3H8v2h1v5.2L6.5 13v2h4.8v6h1.4v-6h4.8v-2L15 10.2V5h1V3Z',
  chat: 'M20 2H4a2 2 0 0 0-2 2v18l4-4h14a2 2 0 0 0 2-2V4a2 2 0 0 0-2-2Z',
  copy: 'M16 1H4a2 2 0 0 0-2 2v14h2V3h12V1Zm3 4H8a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h11a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2Zm0 16H8V7h11v14Z',
  download: 'M5 20h14v-2H5v2ZM19 9h-4V3H9v6H5l7 7 7-7Z',
  personAdd: 'M15 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8Zm-9-2V7H4v3H1v2h3v3h2v-3h3v-2H6Zm9 4c-2.7 0-8 1.3-8 4v2h16v-2c0-2.7-5.3-4-8-4Z',
  leave: 'M10.1 15.6 11.5 17l5-5-5-5-1.4 1.4 2.6 2.6H3v2h9.7l-2.6 2.6ZM19 3H5a2 2 0 0 0-2 2v4h2V5h14v14H5v-4H3v4a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V5a2 2 0 0 0-2-2Z',
};
const SOUND_LABELS = { long1: 'Long 1', short1: 'Short 1', short2: 'Short 2', short3: 'Short 3', short4: 'Short 4', off: 'Off' };
const QUICK_EMOJI = ['👍', '❤️', '😂', '😮', '😢', '🙏'];
const PAGE = 60;
const MAX_FORWARD = 20; // chats one message can be forwarded to at once (the agent's limit)
const TYPING_SHOW_MS = 6000;
const TYPING_SEND_MS = 3000;
const INLINE_IMAGE = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/bmp', 'image/avif']);
const INLINE_VIDEO = new Set(['video/mp4', 'video/webm']);
const INLINE_AUDIO = new Set(['audio/mpeg', 'audio/ogg', 'audio/wav', 'audio/webm']);

const state = {
  me: null,
  convs: [],
  active: null,
  msgs: [],
  hasMore: false,
  loadingOlder: false,
  search: '',
  unread: 0,
  replyTo: null, // message being replied to
  editing: null, // message being edited
  typing: new Map(), // conv -> Map(userId -> {name, until})
  typingSentAt: 0,
  unreadMarker: null, // id of the first unread message when the chat was opened
  unreadMarkerCount: 0,
};

// ---------------------------------------------------------------- API

async function api(path, { method = 'GET', body, form } = {}) {
  const opts = { method, headers: { 'X-VChat': '1' }, credentials: 'same-origin' };
  if (form) opts.body = form;
  else if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  if (res.status === 401) {
    showLocked();
    throw new Error('Not signed in');
  }
  if (!res.ok) {
    let msg = res.statusText;
    try { msg = (await res.json()).error || msg; } catch { /* not JSON */ }
    throw new Error(msg);
  }
  if (res.status === 204) return null;
  return res.json();
}

// upload sends a multipart form with progress reporting (fetch cannot).
function upload(path, form, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', path);
    xhr.setRequestHeader('X-VChat', '1');
    xhr.responseType = 'json';
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
    xhr.onload = () => {
      if (xhr.status === 401) { showLocked(); reject(new Error('Not signed in')); return; }
      if (xhr.status >= 200 && xhr.status < 300) resolve(xhr.response);
      else reject(new Error(xhr.response?.error || xhr.statusText || 'Upload failed'));
    };
    xhr.onerror = () => reject(new Error('Upload failed'));
    xhr.send(form);
  });
}

const enc = encodeURIComponent;
const convById = (id) => state.convs.find((c) => c.id === id);
const activeConv = () => convById(state.active);
const msgById = (id) => state.msgs.find((m) => m.id === id);

function store(key, value) {
  try {
    if (value == null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch { /* storage unavailable */ }
}
function load(key) {
  try { return localStorage.getItem(key); } catch { return null; }
}

// ---------------------------------------------------------------- helpers

function hue(id) {
  let x = 0;
  for (const ch of id || '') x = (x * 31 + ch.charCodeAt(0)) >>> 0;
  return x % 360;
}

function initials(name) {
  const parts = (name || '?').trim().split(/\s+/).filter(Boolean);
  const first = parts[0] ? [...parts[0]][0] : '?';
  const second = parts.length > 1 ? [...parts[parts.length - 1]][0] : '';
  return (first + second).toUpperCase();
}

function avatar({ id, name, group = false, online = false, small = false }) {
  const el = h('span', { class: 'avatar' + (group ? ' group' : '') + (small ? ' sm' : ''), 'aria-hidden': 'true' }, initials(name));
  el.style.setProperty('--hue', hue(id));
  if (online) el.append(h('span', { class: 'dot' }));
  return el;
}

function convAvatar(c) {
  if (c.kind === 'group') return avatar({ id: c.id, name: c.title, group: true });
  return avatar({ id: c.peer.id, name: c.title, online: c.peer.online });
}

function setAvatar(slot, el) {
  slot.replaceWith(el);
  el.id = slot.id;
}

const sameDay = (a, b) => a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
const fmtTime = (ts) => new Date(ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

function shortTime(ts) {
  const d = new Date(ts);
  const now = new Date();
  if (sameDay(d, now)) return fmtTime(ts);
  const y = new Date(now);
  y.setDate(y.getDate() - 1);
  if (sameDay(d, y)) return 'Yesterday';
  if (now - d < 6 * 864e5) return d.toLocaleDateString([], { weekday: 'short' });
  return d.toLocaleDateString();
}

function dayLabel(ts) {
  const d = new Date(ts);
  const now = new Date();
  if (sameDay(d, now)) return 'Today';
  const y = new Date(now);
  y.setDate(y.getDate() - 1);
  if (sameDay(d, y)) return 'Yesterday';
  const opts = { weekday: 'long', day: 'numeric', month: 'long' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString([], opts);
}

function lastSeen(ts) {
  if (!ts) return 'offline';
  const diff = Date.now() - ts;
  if (diff < 60e3) return 'last seen just now';
  if (diff < 3600e3) return `last seen ${Math.round(diff / 60e3)} min ago`;
  const d = new Date(ts);
  if (sameDay(d, new Date())) return `last seen today at ${fmtTime(ts)}`;
  return `last seen ${shortTime(ts)}`;
}

function fmtSize(n) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 ** 2) return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)} KB`;
  if (n < 1024 ** 3) return `${(n / 1024 ** 2).toFixed(1)} MB`;
  return `${(n / 1024 ** 3).toFixed(2)} GB`;
}

function previewText(m) {
  if (m.kind === 'system') return m.text;
  if (m.deleted) return m.mine ? '🚫 You deleted this message' : '🚫 This message was deleted';
  const text = plainText(m.text).replace(/\s+/g, ' ').trim();
  if (m.file) {
    const label = INLINE_IMAGE.has(m.file.mime) ? '📷 Photo' : `📎 ${m.file.name}`;
    return text ? `${label}: ${text}` : label;
  }
  return text;
}

function toast(text, { error = false, sticky = false } = {}) {
  const el = h('div', { class: 'toast' + (error ? ' error' : ''), role: 'status', text });
  $('#toasts').append(el);
  if (!sticky) setTimeout(() => el.remove(), error ? 5000 : 3000);
  return el;
}

function showLocked() {
  $('#locked').classList.remove('hidden');
}

// ---------------------------------------------------------------- me / status

function renderMe() {
  const me = state.me;
  $('#me-name').textContent = me.name;
  setAvatar($('#me-avatar'), avatar({ id: me.id, name: me.name }));
  renderStatus();
}

function renderStatus() {
  if (!state.me) return;
  const online = state.convs.filter((c) => c.kind === 'dm' && c.peer.online).length;
  $('#me-sub').textContent = online === 1 ? '1 person online' : `${online} people online`;
  const addrs = state.me.addrs.length ? state.me.addrs.join(', ') : 'no network';
  $('#lan-status').replaceChildren(h('span', { class: 'live' }), `Connected to LAN · ${addrs}`);
  $('#empty-hint').textContent = online
    ? ''
    : 'No one else is online yet. Others appear automatically when they start V-Chat on the same network.';
}

// The title ends with an invisible marker (U+2060) so the agent can find
// this window and bring it to the front instead of opening another one.
const TITLE_MARK = '\u2060';

function setUnread(total) {
  state.unread = total;
  document.title = (total ? `(${total}) ` : '') + 'V-Chat' + TITLE_MARK;
  $('#favicon').href = total ? '/favicon-unread.png' : '/favicon.png';
}

// ---------------------------------------------------------------- typing

function typingIn(conv) {
  const m = state.typing.get(conv);
  if (!m) return [];
  const now = Date.now();
  const names = [];
  for (const [id, t] of m) {
    if (t.until > now) names.push(t.name);
    else m.delete(id);
  }
  return names;
}

function typingLabel(conv, isGroup) {
  const names = typingIn(conv);
  if (!names.length) return '';
  if (!isGroup) return 'typing…';
  return names.length === 1 ? `${names[0]} is typing…` : `${names.length} people are typing…`;
}

function setTyping(ev) {
  if (!state.typing.has(ev.conv)) state.typing.set(ev.conv, new Map());
  state.typing.get(ev.conv).set(ev.from, { name: ev.name, until: Date.now() + TYPING_SHOW_MS });
  refreshTypingUI();
  setTimeout(refreshTypingUI, TYPING_SHOW_MS + 50);
}

function clearTyping(conv, from) {
  const m = state.typing.get(conv);
  if (m && m.delete(from)) refreshTypingUI();
}

function refreshTypingUI() {
  renderConvs();
  if (state.active) renderHeader();
}

function maybeSendTyping() {
  if (!state.active || state.editing || !$('#input').value.trim()) return;
  const now = Date.now();
  if (now - state.typingSentAt < TYPING_SEND_MS) return;
  state.typingSentAt = now;
  api(`/api/conversations/${enc(state.active)}/typing`, { method: 'POST' }).catch(() => {});
}

// ---------------------------------------------------------------- chat list

async function loadConvs() {
  state.convs = await api('/api/conversations');
  setUnread(state.convs.reduce((n, c) => n + c.unread, 0));
  renderConvs();
  renderStatus();
  if (state.active) renderHeader();
}

let refreshTimer = null;
function scheduleRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(() => loadConvs().catch(() => {}), 120);
}

function renderConvs() {
  const list = $('#conv-list');
  const q = state.search.trim().toLowerCase();
  const items = state.convs.filter((c) => !q || c.title.toLowerCase().includes(q) || (c.peer && c.peer.host.toLowerCase().includes(q)));
  list.replaceChildren(...items.map(convItem));
  if (!items.length) {
    list.append(h('div', { class: 'list-empty', text: q ? 'No matches' : 'Looking for people on your network…' }));
  }
}

function convItem(c) {
  const last = c.last;
  let preview;
  const typing = typingLabel(c.id, c.kind === 'group');
  if (typing) {
    preview = typing;
  } else if (last) {
    preview = previewText(last);
    if (last.kind !== 'system' && !last.deleted) {
      if (last.mine) preview = `You: ${preview}`;
      else if (c.kind === 'group') preview = `${last.fromName}: ${preview}`;
    }
  } else if (c.kind === 'dm') {
    preview = c.peer.online ? `Online${c.peer.host ? ' · ' + c.peer.host : ''}` : lastSeen(c.peer.lastSeen);
  } else {
    preview = `${c.group.members.length} members`;
  }
  const cls = 'conv' + (state.active === c.id ? ' active' : '') + (c.unread ? ' unread' : '');
  const pinTitle = c.pinned ? 'Unpin' : 'Pin to top';
  const row = h('div', { class: cls, role: 'button', tabindex: '0', 'data-id': c.id },
    convAvatar(c),
    h('div', { class: 'conv-body' },
      h('div', { class: 'conv-top' },
        h('span', { class: 'conv-title', text: c.title }),
        c.pinned ? svg(ICON.pin, 'pin', 'Pinned') : null,
        h('span', { class: 'conv-time', text: last ? shortTime(last.ts) : '' })),
      h('div', { class: 'conv-bottom' },
        h('span', { class: 'conv-preview' + (typing ? ' typing' : ''), text: preview }),
        c.unread ? h('span', { class: 'badge', text: c.unread > 99 ? '99+' : String(c.unread) }) : null)),
    h('button', {
      class: 'pin-btn', type: 'button', title: pinTitle, 'aria-label': pinTitle,
      onclick: (e) => { e.stopPropagation(); togglePin(c); },
    }, svg(ICON.pin)));
  row.addEventListener('click', () => openConv(c.id));
  row.addEventListener('keydown', (e) => {
    if ((e.key === 'Enter' || e.key === ' ') && e.target === row) {
      e.preventDefault();
      openConv(c.id);
    }
  });
  return row;
}

async function togglePin(c) {
  try {
    await api(`/api/conversations/${enc(c.id)}/pin`, { method: 'PUT', body: { pinned: !c.pinned } });
    await loadConvs();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

// ---------------------------------------------------------------- conversation

async function openConv(id) {
  if (state.active !== id) {
    cancelCompose();
    closeEmojiPicker();
    hideSuggest();
    state.unreadMarker = null;
  }
  state.active = id;
  store('vchat.active', id);
  $('#app').classList.add('show-chat');
  $('#empty').classList.add('hidden');
  $('#chat-view').classList.remove('hidden');
  renderConvs();
  renderHeader();
  closeNotifications(id);
  $('#messages').replaceChildren();
  try {
    // Load at least all unread messages, so the chat can open at the first one.
    const unread = convById(id)?.unread || 0;
    const limit = Math.min(500, Math.max(PAGE, unread + 20));
    const msgs = await api(`/api/conversations/${enc(id)}/messages?limit=${limit}`);
    if (state.active !== id) return;
    state.msgs = msgs;
    state.hasMore = msgs.length === limit;
    const firstUnread = msgs.find(isUnread);
    state.unreadMarker = firstUnread?.id || null;
    state.unreadMarkerCount = msgs.filter(isUnread).length;
    renderMessages();
    const divider = $('#messages .unread-divider');
    if (divider) divider.scrollIntoView({ block: 'start' });
    else scrollToEnd();
    updateToBottom();
  } catch (e) {
    toast(e.message, { error: true });
  }
  sendUIState();
  if (window.matchMedia('(pointer: fine)').matches) $('#input').focus();
}

function closeConv() {
  cancelCompose();
  closeEmojiPicker();
  hideSuggest();
  state.active = null;
  store('vchat.active', null);
  $('#app').classList.remove('show-chat');
  $('#chat-view').classList.add('hidden');
  $('#empty').classList.remove('hidden');
  renderConvs();
  sendUIState();
}

function renderHeader() {
  const c = activeConv();
  if (!c) return;
  setAvatar($('#chat-avatar'), convAvatar(c));
  $('#chat-name').textContent = c.title;
  const sub = $('#chat-sub');
  sub.classList.remove('online', 'typing');
  $('#chat-title').classList.toggle('clickable', c.kind === 'group');
  $('#chat-info').classList.toggle('hidden', c.kind !== 'group');
  const pin = $('#chat-pin');
  pin.setAttribute('aria-pressed', String(!!c.pinned));
  pin.title = c.pinned ? 'Unpin' : 'Pin to top';
  pin.setAttribute('aria-label', pin.title);
  const typing = typingLabel(c.id, c.kind === 'group');
  if (typing) {
    sub.textContent = typing;
    sub.classList.add('typing');
  } else if (c.kind === 'dm') {
    if (c.peer.online) {
      sub.textContent = `online${c.peer.host ? ' · ' + c.peer.host : ''}`;
      sub.classList.add('online');
    } else {
      sub.textContent = lastSeen(c.peer.lastSeen) + ' · messages will be delivered when they are back';
    }
  } else {
    const names = c.group.members.map((m) => (m.me ? 'You' : m.name));
    sub.textContent = c.group.isMember ? names.join(', ') : 'You are not a member of this group';
  }
  const canSend = c.kind === 'dm' || c.group.isMember;
  $('#composer').classList.toggle('hidden', !canSend);
  if (!canSend) cancelCompose();
  const notice = $('#composer-notice');
  notice.classList.toggle('hidden', canSend);
  notice.textContent = canSend ? '' : 'You can’t send messages to this group because you’re no longer a member.';
}

function isFirst(m, prev) {
  return !prev || prev.from !== m.from || prev.kind === 'system' || m.ts - prev.ts > 5 * 60e3 ||
    !sameDay(new Date(prev.ts), new Date(m.ts));
}

const isUnread = (m) => !m.mine && !m.read && m.kind !== 'system';

function renderMessages() {
  const box = $('#messages');
  readObserver.disconnect();
  visibleIds.clear();
  const nodes = [];
  if (state.hasMore) nodes.push(h('div', { class: 'load-more', text: 'Scroll up for older messages' }));
  let prev = null;
  for (const m of state.msgs) {
    nodes.push(...messageNodes(m, prev));
    prev = m;
  }
  box.replaceChildren(...nodes);
  box.querySelectorAll('.msg.unread-msg').forEach((el) => readObserver.observe(el));
}

// rerender redraws all messages, keeping the scroll position.
function rerender() {
  const box = $('#messages');
  const stick = nearBottom();
  const fromBottom = box.scrollHeight - box.scrollTop;
  renderMessages();
  if (stick) scrollToEnd();
  else box.scrollTop = box.scrollHeight - fromBottom;
}

function messageNodes(m, prev) {
  const out = [];
  if (!prev || !sameDay(new Date(prev.ts), new Date(m.ts))) {
    out.push(h('div', { class: 'day', text: dayLabel(m.ts) }));
  }
  if (m.id === state.unreadMarker) {
    const n = state.unreadMarkerCount;
    out.push(h('div', { class: 'unread-divider', text: n === 1 ? '1 unread message' : `${n} unread messages` }));
  }
  if (m.kind === 'system') {
    out.push(h('div', { class: 'sys', 'data-id': m.id, text: m.text }));
    return out;
  }
  out.push(messageEl(m, isFirst(m, prev) || m.id === state.unreadMarker));
  return out;
}

function messageEl(m, first) {
  const c = activeConv();
  const isGroup = c && c.kind === 'group';
  const bubble = h('div', { class: 'bubble' });
  if (first && !m.mine && isGroup) {
    const from = h('div', { class: 'from', text: m.fromName });
    from.style.setProperty('--hue', hue(m.from));
    bubble.append(from);
  }
  if (m.deleted) {
    bubble.append(h('div', { class: 'text deleted', text: m.mine ? '🚫 You deleted this message' : '🚫 This message was deleted' }));
  } else {
    if (m.forwarded) bubble.append(h('div', { class: 'fwd-label' }, svg(ICON.forward), 'Forwarded'));
    if (m.reply) bubble.append(quoteEl(m.reply));
    if (m.file) bubble.append(fileNode(m.file));
    if (m.text) bubble.append(textNode(m.text));
  }
  const meta = h('span', { class: 'meta', title: new Date(m.sentAt).toLocaleString() });
  if (m.editedAt && !m.deleted) meta.append(h('span', { class: 'edited', text: 'edited ' }));
  meta.append(fmtTime(m.sentAt));
  if (m.mine && m.status) meta.append(tickNode(m.status));
  bubble.append(meta);
  if (m.reactions?.length) {
    bubble.append(h('div', { class: 'reactions' }, m.reactions.map((r) =>
      h('button', { class: 'chip' + (r.mine ? ' mine' : ''), type: 'button', 'data-react': r.emoji, title: r.names.join(', ') },
        r.emoji, r.count > 1 ? h('b', { text: String(r.count) }) : null))));
  }
  const canWrite = !$('#composer').classList.contains('hidden');
  const actions = h('div', { class: 'actions-bar' });
  if (!m.deleted && canWrite) {
    actions.append(actBtn('react', ICON.smile, 'React'), actBtn('reply', ICON.reply, 'Reply'));
    if (editable(m)) actions.append(actBtn('edit', ICON.edit, 'Edit'));
  }
  // Forwarding works from chats you can no longer write in (e.g. a group you left).
  if (!m.deleted) actions.append(actBtn('forward', ICON.forward, 'Forward'));
  if (m.mine && !m.deleted) {
    actions.append(actBtn('info', ICON.info, 'Info'));
    if (canWrite) actions.append(actBtn('delete', ICON.trash, 'Delete for everyone'));
  }
  return h('div', { class: 'msg ' + (m.mine ? 'out' : 'in') + (first ? ' first' : '') + (isUnread(m) ? ' unread-msg' : ''), 'data-id': m.id },
    bubble, actions.childElementCount ? actions : null);
}

function actBtn(act, icon, title) {
  return h('button', { type: 'button', 'data-act': act, title, 'aria-label': title }, svg(icon));
}

function quoteEl(r) {
  const el = h('button', { class: 'quote', type: 'button', 'data-quote': r.id, title: 'Go to message' },
    h('span', { class: 'qname', text: r.missing ? '' : (r.mine ? 'You' : r.fromName) }),
    h('span', { class: 'qtext', text: r.preview }));
  el.style.setProperty('--hue', hue(r.from));
  return el;
}

// ✓ sent, ✓✓ delivered, ○ read (the recipient opened the chat and scrolled
// to the message).
function tickNode(status) {
  const titles = {
    sent: 'Sent — waiting for the recipient to come online',
    delivered: 'Delivered',
    read: 'Read',
  };
  if (status === 'read') {
    const NS = 'http://www.w3.org/2000/svg';
    const s = document.createElementNS(NS, 'svg');
    s.setAttribute('viewBox', '0 0 24 24');
    s.setAttribute('class', 'tick read');
    const t = document.createElementNS(NS, 'title');
    t.textContent = titles.read;
    const c = document.createElementNS(NS, 'circle');
    c.setAttribute('cx', '12');
    c.setAttribute('cy', '12');
    c.setAttribute('r', '6.2');
    s.append(t, c);
    return s;
  }
  return svg(status === 'sent' ? ICON.tick : ICON.ticks, `tick ${status}`, titles[status]);
}

const fileURL = (f, download = false) => `/api/files/${f.hash}` + (download ? '?download=1' : '');

function fileNode(f) {
  if (INLINE_IMAGE.has(f.mime)) {
    const img = h('img', { class: 'media', src: fileURL(f), alt: f.name, loading: 'lazy', title: f.name });
    img.addEventListener('click', () => openLightbox(f));
    img.addEventListener('load', () => { if (nearBottom(400)) scrollToEnd(); }, { once: true });
    return img;
  }
  if (INLINE_VIDEO.has(f.mime)) return h('video', { class: 'media', src: fileURL(f), controls: true, preload: 'metadata' });
  if (INLINE_AUDIO.has(f.mime)) return h('audio', { class: 'media', src: fileURL(f), controls: true, preload: 'metadata' });
  const ext = (f.name.includes('.') ? f.name.split('.').pop() : 'file').slice(0, 4);
  return h('a', { class: 'file', href: fileURL(f, true), download: f.name, title: `Download ${f.name}` },
    h('span', { class: 'ext', text: ext }),
    h('span', {}, h('div', { class: 'fname', text: f.name }), h('div', { class: 'fsize', text: fmtSize(f.size) })));
}

// Messages of only 1-3 emoji are shown large.
const EMOJI_ONLY = /^(?:\p{Extended_Pictographic}|[\u{1F1E6}-\u{1F1FF}]|[#*0-9]\uFE0F?\u20E3)/u;
function isJumbo(text) {
  const t = text.trim();
  if (!t || t.length > 40 || typeof Intl.Segmenter !== 'function') return false;
  const parts = [...new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(t)].map((p) => p.segment).filter((p) => p.trim());
  return parts.length <= 3 && parts.every((p) => EMOJI_ONLY.test(p));
}

// textNode shows message text with links and *bold*, _italic_ and
// ==highlighted== parts (format.js).
function textNode(text) {
  return renderFormatted(h('div', { class: 'text' + (isJumbo(text) ? ' jumbo' : '') }), text);
}

function nearBottom(px = 120) {
  const box = $('#messages');
  return box.scrollHeight - box.scrollTop - box.clientHeight < px;
}

function scrollToEnd() {
  const box = $('#messages');
  box.scrollTop = box.scrollHeight;
}

function addMessage(m) {
  if (m.conv !== state.active || msgById(m.id)) return;
  const stick = m.mine || nearBottom();
  const prev = state.msgs[state.msgs.length - 1] || null;
  state.msgs.push(m);
  const nodes = messageNodes(m, prev);
  $('#messages').append(...nodes);
  for (const el of nodes) if (el.classList.contains('unread-msg')) readObserver.observe(el);
  if (stick) scrollToEnd();
  updateToBottom();
}

function updateMessage(m) {
  const i = state.msgs.findIndex((x) => x.id === m.id);
  if (i < 0) return;
  state.msgs[i] = m;
  const old = $(`.msg[data-id="${CSS.escape(m.id)}"]`);
  if (old) {
    const el = messageEl(m, old.classList.contains('first'));
    readObserver.unobserve(old);
    old.replaceWith(el);
    if (el.classList.contains('unread-msg')) readObserver.observe(el);
  }
  // Replies quoting this message show its new text.
  if (state.msgs.some((x) => x.reply?.id === m.id)) rerender();
}

async function loadOlder() {
  if (!state.hasMore || state.loadingOlder || !state.msgs.length) return;
  state.loadingOlder = true;
  const id = state.active;
  try {
    const older = await api(`/api/conversations/${enc(id)}/messages?limit=${PAGE}&before=${state.msgs[0].ts}`);
    if (state.active !== id) return;
    const box = $('#messages');
    const fromBottom = box.scrollHeight - box.scrollTop;
    state.msgs = older.concat(state.msgs);
    state.hasMore = older.length === PAGE;
    renderMessages();
    box.scrollTop = box.scrollHeight - fromBottom;
  } catch (e) {
    toast(e.message, { error: true });
  } finally {
    state.loadingOlder = false;
  }
}

async function jumpTo(id) {
  while (!msgById(id) && state.hasMore && state.active) {
    const before = state.msgs.length;
    await loadOlder();
    if (state.msgs.length === before) break;
  }
  const el = $(`.msg[data-id="${CSS.escape(id)}"]`);
  if (!el) {
    toast('That message is no longer available');
    return;
  }
  el.scrollIntoView({ block: 'center', behavior: 'smooth' });
  el.classList.remove('flash');
  void el.offsetWidth; // restart the animation
  el.classList.add('flash');
}

// ---------------------------------------------------------------- reading

// A message counts as read only once it has been on screen while this window
// had focus. The agent is told "read up to <ts of the newest seen message>";
// a notification alone never marks anything as read.
const visibleIds = new Set();
const readObserver = new IntersectionObserver((entries) => {
  for (const e of entries) {
    const id = e.target.dataset.id;
    const tall = e.rootBounds && e.intersectionRect.height >= e.rootBounds.height * 0.5;
    if (e.isIntersecting && (e.intersectionRatio >= 0.5 || tall)) visibleIds.add(id);
    else visibleIds.delete(id);
  }
  scheduleReadFlush();
}, { root: document.getElementById('messages'), threshold: [0, 0.5, 1] });

let readTimer = null;
function scheduleReadFlush() {
  clearTimeout(readTimer);
  readTimer = setTimeout(flushRead, 300);
}

async function flushRead() {
  const c = activeConv();
  if (!c || document.visibilityState !== 'visible' || !document.hasFocus()) return;
  let upTo = 0;
  for (const id of visibleIds) {
    const m = msgById(id);
    if (m && isUnread(m) && m.ts > upTo) upTo = m.ts;
  }
  if (!upTo) return;
  let left = 0;
  for (const m of state.msgs) {
    if (!isUnread(m)) continue;
    if (m.ts > upTo) {
      left++;
      continue;
    }
    m.read = true;
    visibleIds.delete(m.id);
    const el = $(`.msg[data-id="${CSS.escape(m.id)}"]`);
    if (el) {
      el.classList.remove('unread-msg');
      readObserver.unobserve(el);
    }
  }
  c.unread = left;
  renderConvs();
  updateToBottom();
  closeNotifications(c.id);
  try {
    await api(`/api/conversations/${enc(c.id)}/read`, { method: 'POST', body: { upTo } });
  } catch { /* retried on the next scroll */ }
  scheduleRefresh();
}

// The "jump to latest" button shows how many unread messages are below.
function updateToBottom() {
  const btn = $('#to-bottom');
  if (!state.active) {
    btn.classList.add('hidden');
    return;
  }
  const unread = state.msgs.filter(isUnread).length;
  btn.classList.toggle('hidden', nearBottom(200) && !unread);
  const badge = $('#to-bottom-count');
  badge.textContent = unread > 99 ? '99+' : String(unread);
  badge.classList.toggle('hidden', !unread);
}

// ---------------------------------------------------------------- message actions

function onMessagesClick(e) {
  const chip = e.target.closest('[data-react]');
  if (chip) {
    const m = msgById(chip.closest('.msg').dataset.id);
    const r = m?.reactions?.find((x) => x.emoji === chip.dataset.react);
    if (m) react(m, r?.mine ? '' : chip.dataset.react);
    return;
  }
  const quote = e.target.closest('[data-quote]');
  if (quote) {
    jumpTo(quote.dataset.quote);
    return;
  }
  const btn = e.target.closest('[data-act]');
  if (btn) {
    const m = msgById(btn.closest('.msg').dataset.id);
    if (!m) return;
    switch (btn.dataset.act) {
      case 'react': openReactPicker(m, btn); break;
      case 'reply': startReply(m); break;
      case 'edit':
        if (editable(m)) startEdit(m);
        else toast(editRuleText());
        break;
      case 'delete': deleteMessage(m); break;
      case 'info': showMessageInfo(m); break;
      case 'forward': openForward(m); break;
    }
    return;
  }
  // Touch devices have no hover: tapping a bubble toggles its actions.
  if (window.matchMedia('(hover: none)').matches) {
    const msg = e.target.closest('.msg');
    if (msg && !e.target.closest('a, img, video, audio')) {
      document.querySelectorAll('.msg.show-actions').forEach((x) => { if (x !== msg) x.classList.remove('show-actions'); });
      msg.classList.toggle('show-actions');
    }
  }
}

async function react(m, emoji) {
  closeReactPicker();
  try {
    updateMessage(await api(`/api/messages/${enc(m.id)}/react`, { method: 'POST', body: { emoji } }));
  } catch (e) {
    toast(e.message, { error: true });
  }
}

function openReactPicker(m, anchor) {
  const picker = $('#react-picker');
  const mine = m.reactions?.find((r) => r.mine)?.emoji;
  picker.replaceChildren(...QUICK_EMOJI.map((e) => h('button', {
    type: 'button', class: e === mine ? 'mine' : null, text: e, title: e === mine ? 'Remove reaction' : 'React',
    onclick: () => react(m, e === mine ? '' : e),
  })), h('button', {
    type: 'button', class: 'more', text: '+', title: 'More emoji', 'aria-label': 'More emoji',
    onclick: () => { closeReactPicker(); openEmojiPicker({ react: m }); },
  }));
  picker.classList.remove('hidden');
  const r = anchor.getBoundingClientRect();
  const w = picker.offsetWidth;
  picker.style.left = Math.max(8, Math.min(window.innerWidth - w - 8, r.left + r.width / 2 - w / 2)) + 'px';
  picker.style.top = Math.max(8, r.top - picker.offsetHeight - 6) + 'px';
}

function closeReactPicker() {
  $('#react-picker').classList.add('hidden');
}

function showComposeBar(title, preview) {
  $('#cb-title').textContent = title;
  $('#cb-preview').textContent = preview;
  $('#compose-bar').classList.remove('hidden');
}

function cancelCompose() {
  const wasEditing = !!state.editing;
  state.replyTo = null;
  state.editing = null;
  $('#compose-bar').classList.add('hidden');
  if (wasEditing) {
    $('#input').value = '';
    autoGrow();
  }
}

function startReply(m) {
  if (state.editing) cancelCompose();
  state.replyTo = m;
  showComposeBar(`Replying to ${m.mine ? 'yourself' : m.fromName}`, previewText(m));
  $('#input').focus();
}

function startEdit(m) {
  state.replyTo = null;
  state.editing = m;
  showComposeBar('Editing message', previewText(m));
  const input = $('#input');
  input.value = m.text;
  autoGrow();
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}

async function deleteMessage(m) {
  if (!confirm('Delete this message for everyone?')) return;
  try {
    await api(`/api/messages/${enc(m.id)}`, { method: 'DELETE' });
    if (state.editing?.id === m.id || state.replyTo?.id === m.id) cancelCompose();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

async function showMessageInfo(m) {
  try {
    const info = await api(`/api/messages/${enc(m.id)}/info`);
    const list = $('#msginfo-list');
    list.replaceChildren(...info.map((r) => h('div', { class: 'person' },
      avatar({ id: r.name, name: r.name, small: true }),
      h('span', { class: 'pname', text: r.name }),
      h('span', { class: 'pmeta', text: `${dayLabel(r.at)}, ${fmtTime(r.at)}` }))));
    if (!info.length) list.append(h('div', { class: 'person pmeta', text: m.status === 'sent' ? 'Not delivered yet' : 'Not read yet' }));
    $('#dlg-msginfo').showModal();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

// ---------------------------------------------------------------- sending

async function sendText() {
  const input = $('#input');
  const text = input.value;
  if (!text.trim() || !state.active) return;
  const editing = state.editing;
  const replyTo = state.replyTo;
  input.value = '';
  autoGrow();
  cancelCompose();
  state.typingSentAt = 0; // typing the next message is announced at once
  hideSuggest();
  try {
    if (editing) {
      updateMessage(await api(`/api/messages/${enc(editing.id)}`, { method: 'PATCH', body: { text } }));
    } else {
      const m = await api(`/api/conversations/${enc(state.active)}/messages`, {
        method: 'POST', body: { text, replyTo: replyTo?.id || '' },
      });
      addMessage(m);
      scheduleRefresh();
    }
  } catch (e) {
    // Keep what was typed. A refused edit (the message was just seen, or is
    // too old) leaves the text in the box so it can be sent as a new message.
    input.value = text;
    autoGrow();
    if (editing) toast(`${e.message}. You can send your text as a new message.`, { error: true });
    else {
      if (replyTo) startReply(replyTo);
      toast(e.message, { error: true });
    }
  }
}

// Own text messages can be edited until someone has seen them, and only
// within the edit window after sending (the agent enforces this too).
function editable(m) {
  const windowMs = (state.me?.editWindowMin || 60) * 60e3;
  return !!m.canEdit && Date.now() - m.sentAt < windowMs;
}

function editRuleText() {
  const min = state.me?.editWindowMin || 60;
  const span = min % 60 === 0 ? (min === 60 ? '1 hour' : `${min / 60} hours`) : `${min} minutes`;
  return `Messages can be edited only until they are seen, and for ${span} after sending.`;
}

async function sendFiles(files) {
  const conv = state.active;
  if (!conv) return;
  if (state.editing) cancelCompose();
  const max = (state.me?.maxFileMB || 500) * 1024 * 1024;
  let replyTo = state.replyTo;
  cancelCompose();
  for (const f of files) {
    if (f.size > max) {
      toast(`“${f.name}” is larger than ${state.me.maxFileMB} MB`, { error: true });
      continue;
    }
    const name = f.name || `pasted-${Date.now()}.${(f.type.split('/')[1] || 'bin').replace(/[^a-z0-9]/gi, '')}`;
    const form = new FormData();
    if (replyTo) form.append('replyTo', replyTo.id);
    form.append('file', f, name);
    replyTo = null; // only the first file is a reply
    const bar = h('i');
    const t = toast('', { sticky: true });
    const label = document.createTextNode(`Sending ${name}…`);
    t.append(label, h('span', { class: 'progress' }, bar));
    try {
      const m = await upload(`/api/conversations/${enc(conv)}/messages`, form, (p) => {
        bar.style.width = `${Math.round(p * 100)}%`;
        label.textContent = `Sending ${name}… ${Math.round(p * 100)}%`;
      });
      addMessage(m);
      scheduleRefresh();
    } catch (e) {
      toast(`${name}: ${e.message}`, { error: true });
    } finally {
      t.remove();
    }
  }
}

function autoGrow() {
  const t = $('#input');
  t.style.height = 'auto';
  t.style.height = Math.min(t.scrollHeight + 2, 160) + 'px';
  t.classList.toggle('scroll', t.scrollHeight + 2 > 160);
}

// ---------------------------------------------------------------- events

function connectEvents() {
  const es = new EventSource('/api/events');
  let opened = false;
  es.onopen = () => {
    if (opened) resync();
    opened = true;
    sendUIState();
  };
  es.onmessage = (e) => {
    try { handleEvent(JSON.parse(e.data)); } catch (err) { console.error(err); }
  };
  es.onerror = () => {
    $('#lan-status').textContent = '● Reconnecting to V-Chat…';
  };
}

async function resync() {
  try {
    state.me = await api('/api/me');
    checkVersion(state.me);
    renderMe();
    await loadConvs();
    if (state.active) {
      const msgs = await api(`/api/conversations/${enc(state.active)}/messages?limit=${PAGE}`);
      state.msgs = msgs;
      state.hasMore = msgs.length === PAGE;
      rerender();
    }
  } catch { /* retried on next reconnect */ }
}

function handleEvent(ev) {
  switch (ev.type) {
    case 'message': {
      const m = ev.data;
      if (!m.mine) clearTyping(m.conv, m.from);
      if (m.conv === state.active) addMessage(m);
      scheduleRefresh();
      break;
    }
    case 'update':
      if (ev.data.conv === state.active) updateMessage(ev.data);
      if (state.editing?.id === ev.data.id && !editable(ev.data)) {
        // Seen while being edited: stop editing but keep the typed text.
        state.editing = null;
        $('#compose-bar').classList.add('hidden');
        toast(`${ev.data.deleted ? 'The message was deleted' : 'The message was just seen'}, so it can no longer be edited. You can send your text as a new message.`);
      }
      scheduleRefresh();
      break;
    case 'status': {
      const { id, status } = ev.data;
      const m = msgById(id);
      if (m) {
        m.status = status;
        const old = $(`.msg[data-id="${CSS.escape(id)}"] .tick`);
        if (old) old.replaceWith(tickNode(status));
      }
      break;
    }
    case 'typing':
      setTyping(ev.data);
      break;
    case 'notify':
      showNotification(ev.data);
      break;
    case 'show': // tray icon or notification clicked while this window is open
      window.focus();
      if (ev.data?.conv && convById(ev.data.conv)) openConv(ev.data.conv);
      break;
    case 'peer':
    case 'group':
    case 'pins':
      scheduleRefresh();
      break;
    case 'deleted':
      if (ev.data.conv === state.active) closeConv();
      scheduleRefresh();
      break;
    case 'unread':
      setUnread(ev.data.total);
      break;
    case 'me':
      state.me = { ...state.me, ...ev.data };
      renderMe();
      renderUpdateStatus();
      checkVersion(state.me);
      sendUIState();
      break;
  }
}

// ---------------------------------------------------------------- notifications

// While this window is open and allowed to, it shows notifications itself:
// clicking one focuses the window on the right chat. Otherwise the tray
// shows native notifications.
const canWebNotify = () => 'Notification' in window && Notification.permission === 'granted';

const shownNotes = new Map(); // conv -> Notification

function showNotification(n) {
  if (!canWebNotify()) return;
  const note = new Notification(n.title, {
    body: n.body,
    icon: '/logo.png',
    tag: n.conv,
    renotify: true,
    silent: true, // V-Chat plays its own sound
    requireInteraction: !!n.persistent, // stays until the chat is opened
  });
  shownNotes.set(n.conv, note);
  note.onclick = () => {
    window.focus();
    if (n.conv) openConv(n.conv);
    note.close();
  };
  note.onclose = () => { if (shownNotes.get(n.conv) === note) shownNotes.delete(n.conv); };
}

function closeNotifications(conv) {
  const note = shownNotes.get(conv);
  if (note) {
    shownNotes.delete(conv);
    note.close();
  }
}

function requestWebNotifications() {
  if ('Notification' in window && Notification.permission === 'default') {
    Notification.requestPermission().then(() => { sendUIState(); renderBrowserNotify(); }).catch(() => {});
  }
}

function sendUIState() {
  const visible = document.visibilityState === 'visible' && document.hasFocus();
  api('/api/ui-state', { method: 'POST', body: { visible, conv: state.active || '', webNotify: canWebNotify() } }).catch(() => {});
}

function renderBrowserNotify() {
  const box = $('#browser-notify');
  if (!('Notification' in window)) {
    box.textContent = state.me?.tray ? 'Notifications are shown by the tray icon.' : '';
    return;
  }
  const p = Notification.permission;
  if (p === 'granted') box.textContent = '✓ This window shows notifications; click one to jump to the chat.';
  else if (p === 'denied') box.textContent = 'Browser notifications are blocked; the tray icon shows them instead.';
  else box.replaceChildren('Allow this window to show notifications (click opens the chat):',
    h('button', { type: 'button', class: 'btn small', text: 'Allow', onclick: requestWebNotifications }));
}

// ---------------------------------------------------------------- emoji picker

// The full emoji set (Unicode, in WhatsApp's categories and Unicode's
// sub-groups, with CLDR keywords for search), drawn by the PC's emoji font.
// Emoji the font cannot draw (newer than the system) are hidden.
const emojiPicker = { data: null, all: null, byEmoji: null, mode: null, maxVersion: Infinity };

function emojiRenders(e, ctx, ref) {
  ctx.clearRect(0, 0, 40, 40);
  ctx.fillText(e, 2, 30);
  const px = ctx.getImageData(0, 0, 40, 40).data;
  let colored = false;
  for (let i = 0; i < px.length && !colored; i += 4) {
    if (px[i + 3] > 64 && Math.max(px[i], px[i + 1], px[i + 2]) - Math.min(px[i], px[i + 1], px[i + 2]) > 40) colored = true;
  }
  // Unsupported sequences draw as several glyphs: wider than one emoji.
  return colored && ctx.measureText(e).width < ref * 1.6;
}

// detectEmojiSupport finds the newest Emoji version the font can draw, using
// one probe emoji per version. If even a basic emoji does not draw in
// colour, detection is unreliable and everything is shown.
async function detectEmojiSupport(data) {
  try { await document.fonts.load('24px "Twemoji Country Flags"', '\u{1F1FA}\u{1F1F8}'); } catch { /* no flag font */ }
  const ctx = h('canvas', { width: '40', height: '40' }).getContext('2d', { willReadFrequently: true });
  if (!ctx) return { maxVersion: Infinity, flags: true };
  ctx.font = `24px ${getComputedStyle(document.documentElement).getPropertyValue('--emoji-font')}`;
  ctx.textBaseline = 'alphabetic';
  const ref = ctx.measureText('\u{1F600}').width;
  if (!emojiRenders('\u{1F600}', ctx, ref)) return { maxVersion: Infinity, flags: true };
  let maxVersion = Infinity;
  data.VERSIONS.forEach((v, i) => {
    if (maxVersion === Infinity && parseFloat(v) >= 12 && !emojiRenders(data.PROBES[i], ctx, ref)) maxVersion = i - 1;
  });
  return { maxVersion, flags: emojiRenders('\u{1F1FA}\u{1F1F8}', ctx, ref) };
}

function recentEmoji() {
  try { return JSON.parse(localStorage.getItem('vchat.recentEmoji') || '[]').filter((e) => typeof e === 'string'); } catch { return []; }
}

function rememberEmoji(e) {
  const list = [e, ...recentEmoji().filter((x) => x !== e)].slice(0, 24);
  try { localStorage.setItem('vchat.recentEmoji', JSON.stringify(list)); } catch { /* storage unavailable */ }
}

// stem reduces a word to a rough stem so "smile" also finds "smiling" and
// "kiss" finds "kisses".
function stem(w) {
  if (w.length > 5 && w.endsWith('ing')) w = w.slice(0, -3);
  else if (w.length > 4 && w.endsWith('ies')) w = w.slice(0, -3) + 'y';
  else if (w.length > 4 && /(ss|sh|ch|x|z)es$/.test(w)) w = w.slice(0, -2);
  else if (w.length > 4 && w.endsWith('ed')) w = w.slice(0, -2);
  else if (w.length > 3 && w.endsWith('s') && !w.endsWith('ss')) w = w.slice(0, -1);
  if (w.length > 3 && w.endsWith('e')) w = w.slice(0, -1);
  return w;
}

const words = (text) => text.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);

async function loadEmoji() {
  if (emojiPicker.data) return;
  if (!emojiPicker.loading) {
    emojiPicker.loading = (async () => {
      const data = await import('/emoji-data.js');
      const support = await detectEmojiSupport(data);
      let order = 0;
      const all = [];
      emojiPicker.data = data.CATEGORIES.map((c) => ({
        key: c.key, label: c.label, icon: c.icon,
        groups: c.groups.map((g) => ({
          label: g.label,
          emoji: (c.key === 'flags' && !support.flags ? [] : g.emoji.filter((e) => e[2] <= support.maxVersion)).map(([e, name, , kw]) => {
            const item = { e, name, lname: name.toLowerCase(), words: words(name), kws: words(kw), order: order++ };
            item.stems = [...item.words, ...item.kws].map(stem);
            all.push(item);
            return item;
          }),
        })).filter((g) => g.emoji.length),
      })).filter((c) => c.groups.length);
      emojiPicker.all = all;
      emojiPicker.byEmoji = new Map(all.map((it) => [it.e, it]));
    })();
  }
  await emojiPicker.loading;
}

function emojiButtons(list) {
  return h('div', { class: 'ep-grid' }, list.map((it) => h('button', { type: 'button', 'data-emoji': it.e, title: it.name, 'aria-label': it.name, text: it.e })));
}

function buildEmojiPicker() {
  const tabs = $('#ep-tabs');
  const body = $('#ep-body');
  const recent = recentEmoji().map((e) => emojiPicker.byEmoji.get(e) || { e, name: e });
  const cats = [...(recent.length ? [{ key: 'recent', label: 'Recent', icon: '\u{1F552}', groups: [{ label: '', emoji: recent }] }] : []), ...emojiPicker.data];
  tabs.replaceChildren(...cats.map((c, i) => h('button', {
    type: 'button', role: 'tab', class: i === 0 ? 'active' : null, title: c.label, 'aria-label': c.label, 'data-cat': c.key, text: c.icon,
    onclick: () => {
      if ($('#ep-search').value) {
        $('#ep-search').value = '';
        buildEmojiPicker();
      }
      $(`#ep-body [data-section="${c.key}"]`)?.scrollIntoView({ block: 'start' });
    },
  })));
  body.replaceChildren(...cats.flatMap((c) => [
    h('h4', { 'data-section': c.key, text: c.label }),
    ...c.groups.flatMap((g) => [c.groups.length > 1 && g.label ? h('h5', { text: g.label }) : null, emojiButtons(g.emoji)]),
  ]).filter(Boolean));
  body.scrollTop = 0;
}

// scoreEmoji ranks an emoji for a search: every query word must match its
// name or keywords (exactly, by stem, or as a prefix).
function scoreEmoji(it, qWords, qStems) {
  let score = 0;
  for (let i = 0; i < qWords.length; i++) {
    const w = qWords[i];
    const st = qStems[i];
    if (it.words.includes(w)) score += 4;
    else if (it.kws.includes(w)) score += 3;
    else if (it.stems.includes(st)) score += 2;
    else if (it.stems.some((t) => t.startsWith(st)) || it.lname.includes(w)) score += 1;
    else return 0;
  }
  if (it.lname.startsWith(qWords.join(' '))) score += 2;
  return score;
}

function searchEmoji(q) {
  const qWords = words(q);
  if (!qWords.length) {
    buildEmojiPicker();
    return;
  }
  const qStems = qWords.map(stem);
  const hits = [];
  for (const it of emojiPicker.all) {
    const sc = scoreEmoji(it, qWords, qStems);
    if (sc) hits.push([sc, it]);
  }
  hits.sort((a, b) => b[0] - a[0] || a[1].order - b[1].order);
  $('#ep-body').replaceChildren(hits.length ? emojiButtons(hits.slice(0, 300).map(([, it]) => it)) : h('div', { class: 'ep-empty', text: 'No emoji found' }));
}

// openEmojiPicker opens the picker to insert into the message box, or with
// {react: message} to react to a message.
async function openEmojiPicker(mode = {}) {
  closeReactPicker();
  closeMenu();
  hideSuggest();
  emojiPicker.mode = mode;
  const picker = $('#emoji-picker');
  picker.classList.remove('hidden');
  picker.setAttribute('aria-label', mode.react ? 'React with an emoji' : 'Emoji');
  $('#emoji-btn').setAttribute('aria-expanded', String(!mode.react));
  if (!emojiPicker.data) {
    $('#ep-body').replaceChildren(h('div', { class: 'ep-empty', text: 'Loading emoji…' }));
    try {
      await loadEmoji();
    } catch (e) {
      $('#ep-body').replaceChildren(h('div', { class: 'ep-empty', text: `Could not load emoji: ${e.message}` }));
      return;
    }
  }
  $('#ep-search').value = '';
  buildEmojiPicker();
  if (window.matchMedia('(pointer: fine)').matches) $('#ep-search').focus();
}

function closeEmojiPicker() {
  $('#emoji-picker').classList.add('hidden');
  $('#emoji-btn').setAttribute('aria-expanded', 'false');
  emojiPicker.mode = null;
}

function insertAtCursor(text, start, end) {
  const t = $('#input');
  start ??= t.selectionStart ?? t.value.length;
  end ??= t.selectionEnd ?? start;
  t.setRangeText(text, start, end, 'end');
  autoGrow();
  maybeSendTyping();
}

// ---------------------------------------------------------------- text formatting

// toggleFormat puts a marker (* bold, _ italic, == highlight) around the
// selected text, line by line (formatting does not cross lines), or takes it
// away if every selected line already has it. Without a selection it inserts
// a pair of markers and puts the cursor between them.
function toggleFormat(mark) {
  const t = $('#input');
  const v = t.value;
  let s = t.selectionStart;
  let e = t.selectionEnd;
  if (s === e) {
    t.setRangeText(mark + mark, s, e, 'end');
    t.setSelectionRange(s + mark.length, s + mark.length);
  } else {
    // "word" selected inside *word*: act on the markers around it.
    if (!v.slice(s, e).includes('\n') && v.slice(s - mark.length, s) === mark && v.slice(e, e + mark.length) === mark && s >= mark.length) {
      s -= mark.length;
      e += mark.length;
    }
    const lines = v.slice(s, e).split('\n');
    const has = (core) => core.length > 2 * mark.length && core.startsWith(mark) && core.endsWith(mark);
    const filled = lines.map((l) => l.trim()).filter(Boolean);
    const remove = filled.length > 0 && filled.every(has);
    const out = lines.map((l) => {
      const core = l.trim();
      if (!core) return l;
      const lead = l.slice(0, l.indexOf(core));
      const trail = l.slice(lead.length + core.length);
      return lead + (remove ? core.slice(mark.length, core.length - mark.length) : mark + core + mark) + trail;
    }).join('\n');
    t.setRangeText(out, s, e, 'select');
  }
  t.focus();
  autoGrow();
  maybeSendTyping();
  updateFormatBar();
}

// The formatting bar shows above the message box while text is selected in it.
function updateFormatBar() {
  const t = $('#input');
  const show = document.activeElement === t && t.selectionStart !== t.selectionEnd;
  $('#format-bar').classList.toggle('hidden', !show);
}

// formatKey returns the marker for a formatting shortcut, or ''.
function formatKey(e) {
  if (!(e.ctrlKey || e.metaKey) || e.altKey) return '';
  const k = e.key.toLowerCase();
  if (!e.shiftKey && k === 'b') return '*';
  if (!e.shiftKey && k === 'i') return '_';
  if (e.shiftKey && k === 'h') return '==';
  return '';
}

function pickEmoji(e) {
  rememberEmoji(e);
  const mode = emojiPicker.mode || {};
  if (mode.react) {
    closeEmojiPicker();
    react(mode.react, e);
    return;
  }
  insertAtCursor(e); // the picker stays open, like WhatsApp
}

// Highlight the tab of the section being scrolled through.
function syncEmojiTab() {
  const body = $('#ep-body');
  let current = null;
  for (const hd of body.querySelectorAll('h4[data-section]')) {
    if (hd.offsetTop - body.offsetTop <= body.scrollTop + 8) current = hd.dataset.section;
  }
  if (!current) return;
  for (const b of $('#ep-tabs').children) b.classList.toggle('active', b.dataset.cat === current);
}

// ---------------------------------------------------------------- emoji suggestions while typing

// After a word like "kiss" a small bar offers matching emoji; a click or Tab
// replaces the word. Very common words are ignored.
const STOPWORDS = new Set(('the and you your for are with not but all can has have had was were this that one out new now get got ' +
  'how its our any who his her she him may see two way use from they them then than what when where will just like').split(' '));
const suggest = { word: null, start: 0, end: 0, items: [], dismissed: null };

function suggestFor(word) {
  const w = word.toLowerCase();
  const st = stem(w);
  const recent = recentEmoji();
  const scored = [];
  for (const it of emojiPicker.all) {
    let sc = it.words.includes(w) ? 3 : it.kws.includes(w) ? 2 : it.stems.includes(st) ? 1 : 0;
    if (!sc) continue;
    const r = recent.indexOf(it.e);
    if (r >= 0) sc += 2 - r / 24; // favour emoji the user picks often
    scored.push([sc, it]);
  }
  scored.sort((a, b) => b[0] - a[0] || a[1].order - b[1].order);
  return scored.slice(0, 7).map(([, it]) => it);
}

function hideSuggest() {
  suggest.word = null;
  $('#emoji-suggest').classList.add('hidden');
}

function updateSuggest() {
  const t = $('#input');
  if (!state.me?.emojiSuggest || t.selectionStart !== t.selectionEnd) {
    hideSuggest();
    return;
  }
  const m = /(?:^|[^\p{L}\p{N}_])(\p{L}{3,24})$/u.exec(t.value.slice(0, t.selectionStart));
  const word = m?.[1];
  if (!word || STOPWORDS.has(word.toLowerCase()) || word === suggest.dismissed) {
    hideSuggest();
    return;
  }
  if (!emojiPicker.all) {
    loadEmoji().then(() => { if ($('#input').value.slice(0, $('#input').selectionStart).endsWith(word)) updateSuggest(); }).catch(() => {});
    return;
  }
  const items = suggestFor(word);
  if (!items.length) {
    hideSuggest();
    return;
  }
  Object.assign(suggest, { word, start: t.selectionStart - word.length, end: t.selectionStart, items });
  $('#emoji-suggest').replaceChildren(
    h('span', { class: 'es-word', text: `${word} →` }),
    ...items.map((it) => h('button', {
      type: 'button', role: 'option', title: it.name, 'aria-label': it.name, text: it.e,
      onmousedown: (e) => e.preventDefault(), // keep the focus in the message box
      onclick: () => acceptSuggest(it),
    })),
    h('span', { class: 'es-hint', text: 'Tab' }),
  );
  $('#emoji-suggest').classList.remove('hidden');
}

function acceptSuggest(it = suggest.items[0]) {
  if (!suggest.word || !it) return;
  rememberEmoji(it.e);
  insertAtCursor(it.e, suggest.start, suggest.end);
  suggest.dismissed = null;
  hideSuggest();
  $('#input').focus();
}

// ---------------------------------------------------------------- context menus

// Right-click menus for chats and messages. Shift + right-click keeps the
// browser's own menu (e.g. to copy part of a message).
function openMenu(e, items) {
  // Drop empty entries and separators at the edges or next to each other.
  const list = [];
  for (const it of items) {
    if (!it || (it === '-' && (!list.length || list[list.length - 1] === '-'))) continue;
    list.push(it);
  }
  while (list[list.length - 1] === '-') list.pop();
  if (!list.length) return;
  e.preventDefault();
  closeReactPicker();
  const el = $('#ctx-menu');
  el.replaceChildren(...list.map((it) => {
    if (it === '-') return h('div', { class: 'ctx-sep', role: 'separator' });
    if (it.emojis) {
      return h('div', { class: 'ctx-emojis' }, it.emojis.map((em) => h('button', {
        type: 'button', role: 'menuitem', class: em === it.mine ? 'mine' : null, text: em,
        title: em === it.mine ? 'Remove reaction' : 'React',
        onclick: () => { closeMenu(); it.onpick(em); },
      })), it.onmore ? h('button', {
        type: 'button', role: 'menuitem', class: 'more', text: '+', title: 'More emoji', 'aria-label': 'More emoji',
        onclick: () => { closeMenu(); it.onmore(); },
      }) : null);
    }
    return h('button', {
      type: 'button', role: 'menuitem', class: 'ctx-item' + (it.danger ? ' danger' : ''), disabled: !!it.disabled,
      onclick: () => { closeMenu(); it.action(); },
    }, svg(it.icon), h('span', { class: 'ctx-label' }, h('span', { text: it.label }), it.hint ? h('small', { text: it.hint }) : null));
  }));
  el.classList.remove('hidden');
  menuScrollTop = $('#messages').scrollTop;
  // Keyboard-opened menus (Menu key, Shift+F10) have no pointer position.
  let x = e.clientX;
  let y = e.clientY;
  if (!x && !y) {
    const r = e.target.getBoundingClientRect();
    x = r.left + 20;
    y = r.top + r.height / 2;
  }
  const r = el.getBoundingClientRect();
  el.style.left = Math.max(8, Math.min(x, window.innerWidth - r.width - 8)) + 'px';
  el.style.top = Math.max(8, Math.min(y, window.innerHeight - r.height - 8)) + 'px';
  el.querySelector('button:not(:disabled)')?.focus();
}

function closeMenu() {
  $('#ctx-menu').classList.add('hidden');
}

// Scroll events can arrive just after the menu opened (e.g. the tail of a
// smooth scroll); only close the menu once the chat has really moved.
let menuScrollTop = 0;
function closeMenuOnScroll() {
  if (Math.abs($('#messages').scrollTop - menuScrollTop) > 8) closeMenu();
}

function onMenuKey(e) {
  const buttons = [...$('#ctx-menu').querySelectorAll('button:not(:disabled)')];
  const i = buttons.indexOf(document.activeElement);
  if (e.key === 'Escape' || e.key === 'Tab') {
    e.preventDefault();
    closeMenu();
  } else if (e.key === 'ArrowDown' || e.key === 'ArrowRight') {
    e.preventDefault();
    buttons[(i + 1) % buttons.length]?.focus();
  } else if (e.key === 'ArrowUp' || e.key === 'ArrowLeft') {
    e.preventDefault();
    buttons[(i - 1 + buttons.length) % buttons.length]?.focus();
  }
}

function convMenu(c) {
  const isDM = c.kind === 'dm';
  let hint = null;
  if (!c.canDelete) hint = isDM ? `After ${state.me.inactiveDays} days offline` : 'Leave the group first';
  return [
    { label: 'Open', icon: ICON.chat, action: () => openConv(c.id) },
    { label: c.pinned ? 'Unpin' : 'Pin to top', icon: ICON.pin, action: () => togglePin(c) },
    c.unread ? { label: 'Mark as read', icon: ICON.ticks, action: () => markConvRead(c) } : null,
    '-',
    isDM ? { label: 'Add to group…', icon: ICON.personAdd, action: () => openAddToGroup(c) } : null,
    !isDM ? { label: 'Group info', icon: ICON.info, action: async () => { await openConv(c.id); openGroupInfo(); } } : null,
    !isDM && c.group.isMember ? { label: 'Leave group', icon: ICON.leave, danger: true, action: () => leaveGroup(c) } : null,
    '-',
    { label: 'Delete chat', icon: ICON.trash, danger: true, disabled: !c.canDelete, hint, action: () => deleteConv(c) },
  ];
}

function messageMenu(m, el, target) {
  const canWrite = !$('#composer').classList.contains('hidden');
  const mine = m.reactions?.find((r) => r.mine)?.emoji;
  const sel = window.getSelection();
  const selected = sel && !sel.isCollapsed && el.contains(sel.anchorNode) ? sel.toString() : '';
  const link = target.closest('.text a');
  const live = !m.deleted;
  return [
    live && canWrite ? {
      emojis: QUICK_EMOJI, mine, onpick: (em) => react(m, em === mine ? '' : em), onmore: () => openEmojiPicker({ react: m }),
    } : null,
    live && canWrite ? { label: 'Reply', icon: ICON.reply, action: () => startReply(m) } : null,
    live ? { label: 'Forward…', icon: ICON.forward, action: () => openForward(m) } : null,
    live && (selected || m.text) ? { label: selected ? 'Copy selection' : 'Copy text', icon: ICON.copy, action: () => copyText(selected || m.text) } : null,
    link ? { label: 'Copy link', icon: ICON.copy, action: () => copyText(link.href) } : null,
    live && m.file ? { label: 'Download', icon: ICON.download, action: () => downloadFile(m.file) } : null,
    editable(m) && canWrite ? { label: 'Edit', icon: ICON.edit, action: () => startEdit(m) } : null,
    m.mine && live ? { label: 'Info', icon: ICON.info, action: () => showMessageInfo(m) } : null,
    '-',
    m.mine && live && canWrite ? { label: 'Delete for everyone', icon: ICON.trash, danger: true, action: () => deleteMessage(m) } : null,
  ];
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const t = h('textarea', { class: 'hidden' });
    t.value = text;
    document.body.append(t);
    t.select();
    document.execCommand('copy');
    t.remove();
  }
  toast('Copied');
}

function downloadFile(f) {
  const a = h('a', { href: fileURL(f, true), download: f.name });
  document.body.append(a);
  a.click();
  a.remove();
}

async function markConvRead(c) {
  try {
    await api(`/api/conversations/${enc(c.id)}/read`, { method: 'POST' });
    if (c.id === state.active) {
      state.msgs.forEach((m) => { m.read = true; });
      rerender();
      updateToBottom();
    }
    closeNotifications(c.id);
    await loadConvs();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

async function deleteConv(c) {
  const what = c.kind === 'dm' ? `the chat with ${c.title}` : `the group chat “${c.title}”`;
  if (!confirm(`Delete ${what}? Its messages are removed from this computer.`)) return;
  try {
    await api(`/api/conversations/${enc(c.id)}`, { method: 'DELETE' });
    if (c.id === state.active) closeConv();
    await loadConvs();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

function openAddToGroup(c) {
  const groups = state.convs.filter((g) => g.kind === 'group' && g.group.isAdmin && !g.group.members.some((m) => m.id === c.peer.id));
  $('#addto-title').textContent = `Add ${c.title} to a group`;
  const list = $('#addto-list');
  list.replaceChildren(...groups.map((g) => h('div', { class: 'person' },
    avatar({ id: g.id, name: g.title, group: true, small: true }),
    h('span', { class: 'pname', text: g.title }),
    h('span', { class: 'pmeta', text: `${g.group.members.length} members` }),
    h('button', { class: 'btn small', type: 'button', text: 'Add', onclick: () => addToGroup(g, c) }))));
  if (!groups.length) list.append(h('div', { class: 'person pmeta', text: 'No group you manage can take this person. Create a new one:' }));
  $('#addto-new').onclick = () => {
    $('#dlg-addto').close();
    openNewGroup([c.peer.id]).catch((e) => toast(e.message, { error: true }));
  };
  $('#dlg-addto').showModal();
}

async function addToGroup(g, c) {
  try {
    await api(`/api/groups/${enc(g.group.id)}`, { method: 'PATCH', body: { add: [c.peer.id] } });
    $('#dlg-addto').close();
    toast(`${c.title} was added to “${g.title}”`);
    await loadConvs();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

// ---------------------------------------------------------------- forward

const fwd = { msg: null, picked: new Set() };

// Chats a message can be forwarded to: every person, and groups you are in.
function forwardTargets() {
  return state.convs.filter((c) => c.kind === 'dm' || c.group?.isMember);
}

function openForward(m) {
  if (!m || m.deleted) return;
  closeMenu();
  fwd.msg = m;
  fwd.picked = new Set();
  const thumb = m.file && INLINE_IMAGE.has(m.file.mime) ? h('img', { src: fileURL(m.file), alt: '' }) : null;
  $('#forward-preview').replaceChildren(thumb, h('span', { class: 'fwd-text', text: previewText(m) }));
  $('#forward-filter').value = '';
  renderForwardList();
  $('#dlg-forward').showModal();
  $('#forward-filter').focus();
}

function renderForwardList() {
  const q = $('#forward-filter').value.trim().toLowerCase();
  const items = forwardTargets().filter((c) => !q || c.title.toLowerCase().includes(q) || (c.peer && c.peer.host.toLowerCase().includes(q)));
  const list = $('#forward-list');
  list.replaceChildren(...items.map((c) => {
    const isGroup = c.kind === 'group';
    const box = h('input', { type: 'checkbox', value: c.id, checked: fwd.picked.has(c.id) });
    box.addEventListener('change', () => {
      if (box.checked && fwd.picked.size >= MAX_FORWARD) {
        box.checked = false;
        toast(`You can forward to at most ${MAX_FORWARD} chats at once`);
        return;
      }
      if (box.checked) fwd.picked.add(c.id);
      else fwd.picked.delete(c.id);
      updateForwardCount();
    });
    return h('label', { class: 'person' }, box,
      isGroup ? avatar({ id: c.id, name: c.title, group: true, small: true })
        : avatar({ id: c.peer.id, name: c.title, online: c.peer.online, small: true }),
      h('span', { class: 'pname', text: c.title }),
      h('span', { class: 'pmeta', text: isGroup ? `${c.group.members.length} members` : (c.peer.online ? 'online' : 'offline') }));
  }));
  if (!items.length) list.append(h('div', { class: 'person pmeta', text: q ? 'No matches' : 'No chats to forward to yet' }));
  updateForwardCount();
}

function updateForwardCount() {
  const n = fwd.picked.size;
  $('#forward-count').textContent = n ? `${n} selected` : '';
  const send = $('#forward-send');
  send.disabled = !n;
  send.textContent = n > 1 ? `Forward to ${n} chats` : 'Forward';
}

async function sendForward(e) {
  e.preventDefault();
  const m = fwd.msg;
  const to = [...fwd.picked];
  if (!m || !to.length) return;
  const send = $('#forward-send');
  send.disabled = true;
  try {
    const res = await api(`/api/messages/${enc(m.id)}/forward`, { method: 'POST', body: { to } });
    $('#dlg-forward').close();
    for (const x of res.messages || []) addMessage(x); // shows it if it went to the open chat
    const title = convById(to[0])?.title;
    toast(to.length === 1 && title ? `Forwarded to ${title}` : `Forwarded to ${to.length} chats`);
    scheduleRefresh();
  } catch (err) {
    toast(err.message, { error: true });
    updateForwardCount();
  }
}

// ---------------------------------------------------------------- dialogs

function peopleChecklist(container, peers, filter = '') {
  const q = filter.trim().toLowerCase();
  const sorted = [...peers].sort((a, b) => (b.online - a.online) || a.name.localeCompare(b.name));
  const checked = new Set([...container.querySelectorAll('input:checked')].map((i) => i.value));
  container.replaceChildren(...sorted
    .filter((p) => !q || p.name.toLowerCase().includes(q) || p.host.toLowerCase().includes(q))
    .map((p) => h('label', { class: 'person' },
      h('input', { type: 'checkbox', value: p.id, checked: checked.has(p.id) }),
      avatar({ id: p.id, name: p.name, online: p.online, small: true }),
      h('span', { class: 'pname', text: p.name }),
      h('span', { class: 'pmeta', text: p.online ? 'online' : 'offline' }))));
}

async function openNewGroup(preselect = []) {
  const dlg = $('#dlg-group');
  const peers = await api('/api/peers');
  $('#group-name').value = '';
  $('#group-filter').value = '';
  const box = $('#group-people');
  box.replaceChildren();
  peopleChecklist(box, peers);
  box.querySelectorAll('input').forEach((i) => { if (preselect.includes(i.value)) i.checked = true; });
  $('#group-filter').oninput = (e) => peopleChecklist(box, peers, e.target.value);
  dlg.showModal();
  $('#group-name').focus();
}

async function createGroup(e) {
  e.preventDefault();
  const name = $('#group-name').value.trim();
  const members = [...$('#group-people').querySelectorAll('input:checked')].map((i) => i.value);
  if (!name) return;
  if (!members.length) {
    toast('Pick at least one person', { error: true });
    return;
  }
  try {
    const g = await api('/api/groups', { method: 'POST', body: { name, members } });
    $('#dlg-group').close();
    await loadConvs();
    openConv(`g:${g.id}`);
  } catch (err) {
    toast(err.message, { error: true });
  }
}

async function openGroupInfo() {
  const c = activeConv();
  if (!c || c.kind !== 'group') return;
  const g = c.group;
  $('#info-title').textContent = g.name;
  $('#info-name').value = g.name;
  $('#info-rename').classList.toggle('hidden', !g.isAdmin);
  $('#info-count').textContent = `${g.members.length} members`;
  $('#info-members').replaceChildren(...g.members.map((m) => h('div', { class: 'person' },
    avatar({ id: m.id, name: m.name, online: m.online && !m.me, small: true }),
    h('span', { class: 'pname', text: m.me ? `${m.name} (you)` : m.name }),
    m.admin ? h('span', { class: 'tag', text: 'admin' }) : null,
    g.isAdmin && !m.me ? h('button', { class: 'btn small danger', type: 'button', text: 'Remove', onclick: () => updateGroup({ remove: [m.id] }) }) : null)));
  const addWrap = $('#info-add-wrap');
  addWrap.classList.toggle('hidden', !g.isAdmin);
  if (g.isAdmin) {
    const memberIds = new Set(g.members.map((m) => m.id));
    const peers = (await api('/api/peers')).filter((p) => !memberIds.has(p.id));
    const box = $('#info-add');
    box.replaceChildren();
    peopleChecklist(box, peers);
    addWrap.classList.toggle('hidden', !peers.length);
  }
  $('#info-leave').classList.toggle('hidden', !g.isMember);
  const dlg = $('#dlg-info');
  if (!dlg.open) dlg.showModal();
}

async function updateGroup(change) {
  const c = activeConv();
  if (!c) return;
  try {
    await api(`/api/groups/${enc(c.group.id)}`, { method: 'PATCH', body: change });
    await loadConvs();
    openGroupInfo();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

async function leaveGroup(c = activeConv()) {
  if (!c || !confirm(`Leave “${c.title}”? You will stop receiving its messages.`)) return;
  try {
    await api(`/api/groups/${enc(c.group.id)}/leave`, { method: 'POST' });
    $('#dlg-info').close();
    await loadConvs();
  } catch (e) {
    toast(e.message, { error: true });
  }
}

function openSettings() {
  const me = state.me;
  $('#set-name').value = me.name;
  $('#set-notify').checked = me.notifications;
  $('#set-persistent').checked = me.persistentNotify;
  $('#set-preview').checked = me.notifyPreview;
  $('#set-receipts').checked = me.readReceipts;
  $('#set-emoji-suggest').checked = me.emojiSuggest;
  const sel = $('#set-sound');
  sel.replaceChildren(...[...(me.sounds || []), 'off'].map((n) => h('option', { value: n, text: SOUND_LABELS[n] || n })));
  sel.value = me.sound || 'off';
  $('#set-autostart-row').classList.toggle('hidden', !me.autostartAvailable);
  $('#set-autoupdate-row').classList.toggle('hidden', !me.update?.enabled);
  $('#set-autoupdate').checked = !!me.update?.auto;
  renderUpdateStatus();
  $('#set-autostart').checked = !!me.autostart;
  $('#set-autostart-label').textContent = me.os === 'windows' ? 'Start V-Chat when Windows starts' : 'Start V-Chat when I sign in';
  renderBrowserNotify();
  $('#about-version').textContent = me.version;
  const donate = $('#donate');
  const url = /^https?:\/\//i.test(me.donateURL || '') ? me.donateURL : '';
  donate.classList.toggle('hidden', !url);
  if (url) donate.href = url;
  const rows = [
    ['Your ID', me.id],
    ['Computer', me.host],
    ['LAN address', me.addrs.join(', ') || '—'],
    ['P2P port', String(me.p2pPort)],
  ];
  if (me.dataDir) rows.push(['Data folder', me.portable ? `${me.dataDir} (portable)` : me.dataDir]);
  $('#about').replaceChildren(...rows.flatMap(([k, v]) => [h('dt', { text: k }), h('dd', { text: v })]));
  $('#dlg-settings').showModal();
  $('#set-name').focus();
}

// ---------------------------------------------------------------- updates

function updateText(u) {
  if (!u) return '';
  if (!u.enabled) return `Network updates are off: ${u.reason}.`;
  switch (u.state) {
    case 'available':
      return u.auto ? `Version ${u.target} was found on the network and will be downloaded shortly.`
        : `Version ${u.target} is available on the network.`;
    case 'downloading': return `Downloading version ${u.target} from a colleague…`;
    case 'ready': return `Version ${u.target} is ready; it installs when you are not using V-Chat.`;
    case 'installing': return `Installing version ${u.target}…`;
    case 'failed': return `Updating to ${u.target} failed: ${u.error}`;
  }
  return `Version ${u.version} is up to date.`;
}

function renderUpdateStatus() {
  $('#update-status').textContent = updateText(state.me?.update);
}

// After a network update the agent restarts; this page then reloads itself
// so that it runs the new version's UI too.
function checkVersion(me) {
  if (state.pageVersion && me.version !== state.pageVersion && !state.reloading) {
    state.reloading = true;
    toast(`V-Chat was updated to ${me.version}. Reloading…`, { sticky: true });
    setTimeout(() => location.reload(), 1500);
  }
}

function previewSound(name) {
  if (name && name !== 'off') api(`/api/sounds/${enc(name)}/play`, { method: 'POST' }).catch(() => {});
}

async function saveSettings(e) {
  e.preventDefault();
  const body = {
    name: $('#set-name').value,
    notifications: $('#set-notify').checked,
    persistentNotify: $('#set-persistent').checked,
    notifyPreview: $('#set-preview').checked,
    sound: $('#set-sound').value,
    readReceipts: $('#set-receipts').checked,
    emojiSuggest: $('#set-emoji-suggest').checked,
  };
  if (state.me.autostartAvailable) body.autostart = $('#set-autostart').checked;
  if (state.me.update?.enabled) body.autoUpdate = $('#set-autoupdate').checked;
  try {
    state.me = await api('/api/me', { method: 'PUT', body });
    renderMe();
    $('#dlg-settings').close();
  } catch (err) {
    toast(err.message, { error: true });
  }
}

function openLightbox(f) {
  $('#lightbox-img').src = fileURL(f);
  $('#lightbox-img').alt = f.name;
  const dl = $('#lightbox-dl');
  dl.href = fileURL(f, true);
  dl.download = f.name;
  $('#lightbox').classList.remove('hidden');
}

// ---------------------------------------------------------------- wiring

function openFromHash() {
  const m = /^#c=((?:dm|g):[0-9a-f]{32})$/.exec(location.hash);
  if (!m) return false;
  history.replaceState(null, '', location.pathname);
  if (!convById(m[1])) return false;
  openConv(m[1]);
  return true;
}

function wire() {
  $('#search').addEventListener('input', (e) => { state.search = e.target.value; renderConvs(); });
  $('#new-group').addEventListener('click', () => openNewGroup().catch((e) => toast(e.message, { error: true })));
  $('#group-form').addEventListener('submit', createGroup);
  $('#forward-form').addEventListener('submit', sendForward);
  $('#forward-filter').addEventListener('input', renderForwardList);
  $('#me-btn').addEventListener('click', openSettings);
  $('#settings-btn').addEventListener('click', openSettings);
  $('#sound-preview').addEventListener('click', () => previewSound($('#set-sound').value));
  $('#set-sound').addEventListener('change', (e) => previewSound(e.target.value));
  $('#chat-pin').addEventListener('click', () => { const c = activeConv(); if (c) togglePin(c); });
  $('#to-bottom').addEventListener('click', () => { scrollToEnd(); updateToBottom(); });
  $('#settings-form').addEventListener('submit', saveSettings);
  $('#chat-info').addEventListener('click', () => openGroupInfo().catch((e) => toast(e.message, { error: true })));
  $('#chat-title').addEventListener('click', () => { if (activeConv()?.kind === 'group') openGroupInfo(); });
  $('#info-save').addEventListener('click', () => updateGroup({ name: $('#info-name').value }));
  $('#info-add-btn').addEventListener('click', () => {
    const add = [...$('#info-add').querySelectorAll('input:checked')].map((i) => i.value);
    if (add.length) updateGroup({ add });
  });
  $('#info-leave').addEventListener('click', () => leaveGroup());
  document.querySelectorAll('[data-close]').forEach((b) => b.addEventListener('click', () => b.closest('dialog').close()));
  $('#back').addEventListener('click', closeConv);
  $('#cb-close').addEventListener('click', () => { cancelCompose(); $('#input').focus(); });
  $('#messages').addEventListener('click', onMessagesClick);
  $('#conv-list').addEventListener('contextmenu', (e) => {
    const row = e.target.closest('.conv');
    const c = row && convById(row.dataset.id);
    if (c && !e.shiftKey) openMenu(e, convMenu(c));
  });
  $('#messages').addEventListener('contextmenu', (e) => {
    const el = e.target.closest('.msg');
    const m = el && msgById(el.dataset.id);
    if (m && !e.shiftKey) openMenu(e, messageMenu(m, el, e.target));
  });
  $('#ctx-menu').addEventListener('keydown', onMenuKey);
  window.addEventListener('blur', closeMenu);
  window.addEventListener('resize', closeMenu);

  const input = $('#input');
  $('#composer').addEventListener('submit', (e) => { e.preventDefault(); sendText(); });
  input.addEventListener('keydown', (e) => {
    const mark = formatKey(e);
    if (mark) {
      e.preventDefault();
      toggleFormat(mark);
      return;
    }
    if (suggest.word && e.key === 'Tab' && !e.shiftKey) {
      e.preventDefault();
      acceptSuggest();
      return;
    }
    if (suggest.word && e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      suggest.dismissed = suggest.word;
      hideSuggest();
      return;
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      sendText();
    } else if (e.key === 'Escape' && (state.replyTo || state.editing)) {
      e.preventDefault();
      cancelCompose();
    } else if (e.key === 'ArrowUp' && !input.value) {
      // Edit the last message you sent, like in most chat apps.
      const last = [...state.msgs].reverse().find((m) => m.mine && m.kind === 'text' && !m.deleted);
      if (last) {
        e.preventDefault();
        if (editable(last)) startEdit(last);
        else toast(editRuleText());
      }
    }
  });
  input.addEventListener('input', () => { autoGrow(); maybeSendTyping(); updateSuggest(); updateFormatBar(); });
  for (const ev of ['select', 'keyup', 'mouseup', 'focus', 'blur']) input.addEventListener(ev, updateFormatBar);
  document.addEventListener('selectionchange', () => { if (document.activeElement === input) updateFormatBar(); });
  const formatBar = $('#format-bar');
  // Keep the text selected while a button is pressed.
  formatBar.addEventListener('mousedown', (e) => e.preventDefault());
  formatBar.addEventListener('click', (e) => {
    const b = e.target.closest('[data-format]');
    if (b) toggleFormat(b.dataset.format);
  });
  input.addEventListener('click', updateSuggest);
  input.addEventListener('keyup', (e) => { if (e.key.startsWith('Arrow') || e.key === 'Home' || e.key === 'End') updateSuggest(); });
  input.addEventListener('blur', () => setTimeout(() => { if (document.activeElement !== input) hideSuggest(); }, 0));
  input.addEventListener('paste', (e) => {
    const files = [...(e.clipboardData?.files || [])];
    if (files.length) {
      e.preventDefault();
      sendFiles(files);
    }
  });
  $('#attach').addEventListener('click', () => $('#file-input').click());
  $('#emoji-btn').addEventListener('click', () => {
    if (!$('#emoji-picker').classList.contains('hidden') && !emojiPicker.mode?.react) {
      closeEmojiPicker();
      $('#input').focus();
    } else {
      openEmojiPicker();
    }
  });
  $('#ep-body').addEventListener('click', (e) => {
    const b = e.target.closest('[data-emoji]');
    if (b) pickEmoji(b.dataset.emoji);
  });
  $('#ep-body').addEventListener('scroll', syncEmojiTab);
  $('#ep-search').addEventListener('input', (e) => searchEmoji(e.target.value));
  $('#ep-search').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { // pick the first match
      e.preventDefault();
      const first = $('#ep-body [data-emoji]');
      if (first) pickEmoji(first.dataset.emoji);
    }
  });
  $('#file-input').addEventListener('change', (e) => {
    sendFiles([...e.target.files]);
    e.target.value = '';
  });

  const view = $('#chat-view');
  const drop = $('#drop');
  let depth = 0;
  const hasFiles = (e) => [...(e.dataTransfer?.types || [])].includes('Files');
  view.addEventListener('dragenter', (e) => { if (hasFiles(e) && !$('#composer').classList.contains('hidden')) { depth++; drop.classList.remove('hidden'); } });
  view.addEventListener('dragleave', () => { if (--depth <= 0) { depth = 0; drop.classList.add('hidden'); } });
  view.addEventListener('dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  view.addEventListener('drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    depth = 0;
    drop.classList.add('hidden');
    if (!$('#composer').classList.contains('hidden')) sendFiles([...e.dataTransfer.files]);
  });

  $('#messages').addEventListener('scroll', () => {
    closeReactPicker();
    closeMenuOnScroll();
    updateToBottom();
    if ($('#messages').scrollTop < 80) loadOlder();
  });
  $('#lightbox').addEventListener('click', (e) => { if (e.target.id !== 'lightbox-dl') $('#lightbox').classList.add('hidden'); });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#react-picker, [data-act="react"]')) closeReactPicker();
    if (!e.target.closest('#ctx-menu')) closeMenu();
    if (!e.target.closest('#emoji-picker, #emoji-btn, #react-picker, #ctx-menu, #input')) closeEmojiPicker();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    if (!$('#emoji-picker').classList.contains('hidden')) {
      closeEmojiPicker();
      $('#input').focus();
    }
    closeReactPicker();
    closeMenu();
    if (!$('#lightbox').classList.contains('hidden')) $('#lightbox').classList.add('hidden');
  });

  document.addEventListener('visibilitychange', () => { sendUIState(); flushRead(); });
  window.addEventListener('focus', () => { sendUIState(); flushRead(); });
  window.addEventListener('blur', sendUIState);
  window.addEventListener('hashchange', openFromHash);
  setInterval(sendUIState, 20000);
  setInterval(() => { if (state.active) renderHeader(); }, 60000); // refresh "last seen"
  document.addEventListener('click', requestWebNotifications, { once: true });
}

async function main() {
  wire();
  try {
    state.me = await api('/api/me');
  } catch {
    return; // locked screen is shown on 401
  }
  state.pageVersion = state.me.version;
  const seen = load('vchat.version');
  if (seen && seen !== state.me.version) toast(`V-Chat was updated to ${state.me.version}`);
  store('vchat.version', state.me.version);
  renderMe();
  await loadConvs();
  connectEvents();
  if (!openFromHash()) {
    const last = load('vchat.active');
    if (last && convById(last) && window.matchMedia('(min-width: 761px)').matches) openConv(last);
  }
  sendUIState();
}

main();
