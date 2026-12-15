// Mind web UI: a galaxy of subjects and posts. Vanilla JS, no build step.
'use strict';

const KINDS = ['idea', 'decision', 'conclusion', 'question', 'issue', 'summary', 'external'];
const STATUSES = ['active', 'parked', 'answered', 'resolved', 'rejected', 'superseded', 'archived'];
const DIM_STATUSES = new Set(['rejected', 'superseded', 'archived']);
// Issues read better as open/resolved than active/resolved.
function statusTag(p, extra = {}) {
  const open = p.kind === 'issue' && (p.status === 'active' || p.status === 'parked');
  const label = open ? (p.status === 'parked' ? 'open (parked)' : 'open') : p.status;
  return h('span', { class: `tag status-${open ? 'open' : p.status}`, ...extra }, label);
}
const REL_COLORS = {
  about: 'rgba(130,150,200,0.16)', contradicts: '#ff4d5e', supersedes: '#b18cff', refines: '#3fd0c9',
  answers: '#6ee07a', part_of: '#ffd27a', relates_to: '#7f9bd6',
};
const SUBJECT_COLORS = { project: '#ffd27a', topic: '#8fb8ff' };
// The stored kind stays `topic`; the UI calls non-project subjects just "subject".
const subjectKindLabel = (k) => (k === 'project' ? 'project' : 'subject');
const HALF_LIFE_DAYS = 14;

const $ = (sel) => document.querySelector(sel);
const state = {
  focus: [], pins: {}, focused: new Set(), focusArea: null, parents: new Map(),
  favorites: new Set(),
  token: null, me: null, authors: new Map(), human: null,
  nodes: new Map(), edges: [], view: '3d', graph: null, highlight: null,
  filters: { hiddenAuthors: new Set(), hiddenKinds: new Set(), hiddenStatuses: new Set(), subject: '', since: '', hideAbout: false },
  detail: null, activitySince: '1d', lastGraphJSON: '',
};

// ---------- utilities ----------
function h(tag, attrs = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'style') el.style.cssText = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'html') el.innerHTML = v; // only ever pass sanitized html
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat()) {
    if (kid == null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
function setKids(el, ...kids) { el.replaceChildren(...kids.flat().filter((k) => k != null && k !== false)); }
async function copyText(text) {
  try { await navigator.clipboard.writeText(text); return true; } catch { /* insecure context (plain http): fall back */ }
  const ta = h('textarea', { style: 'position:fixed;opacity:0' }, text);
  document.body.append(ta); ta.select();
  try { return document.execCommand('copy'); } catch { return false; } finally { ta.remove(); }
}
function idTag(id) {
  const tag = h('button', { class: 'tag id-tag', title: 'Copy id', onclick: async () => {
    tag.textContent = (await copyText(id)) ? 'copied' : 'copy failed';
    setTimeout(() => { tag.textContent = id; }, 1200);
  } }, id);
  return tag;
}
const md = (text) => {
  const div = document.createElement('div');
  div.innerHTML = DOMPurify.sanitize(marked.parse(text || '', { gfm: true, breaks: true }), { USE_PROFILE: { html: true } });
  linkify(div);
  return div.innerHTML;
};
// Turns bare URLs and post/subject ids in text into links. Text inside links, code and buttons is left alone.
const LINKIFY_RE = /\bhttps?:\/\/[^\s<>"']*[^\s<>"'.,;:!?)\]]|\b[ps]_[0-9a-z]{26}\b/g;
function linkify(root) {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode: (n) => (n.parentElement?.closest('a, code, pre, button') ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT),
  });
  const texts = [];
  while (walker.nextNode()) texts.push(walker.currentNode);
  for (const t of texts) {
    const s = t.nodeValue;
    const matches = [...s.matchAll(LINKIFY_RE)];
    if (!matches.length) continue;
    const out = [];
    let last = 0;
    for (const m of matches) {
      const id = m[0].startsWith('http') ? null : m[0];
      out.push(s.slice(last, m.index), h('a', { href: id ? '/' + id : m[0] }, m[0]));
      last = m.index + m[0].length;
    }
    out.push(s.slice(last));
    t.replaceWith(...out.filter((x) => x !== ''));
  }
  for (const a of root.querySelectorAll('a[href^="http"]')) { a.target = '_blank'; a.rel = 'noopener noreferrer'; }
}
const linkified = (el) => { linkify(el); return el; };

// ---------- files (attachments) ----------
// A file is referenced in text as ![name](/api/files/<sha256>.<ext>). Downloads need the bearer
// token, so <img src> can't load them: references become placeholders (no src, so nothing loads),
// and hydrateFiles fetches each with the token and shows it from a blob: URL.
const FILE_NAME = '[0-9a-f]{64}\\.(?:png|jpg|gif|webp|webm)';
const FILE_SRC_RE = new RegExp(`^/api/files/(${FILE_NAME})$`);
const FILE_REF_RE = new RegExp(`!\\[([^\\]\\n]*)\\]\\(/api/files/(${FILE_NAME})\\)`, 'g');
const UPLOAD_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'video/webm'];
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName !== 'IMG') return;
  const m = FILE_SRC_RE.exec(node.getAttribute('src') || '');
  if (m) { node.removeAttribute('src'); node.setAttribute('data-file', m[1]); }
});
const filePlaceholder = (name, alt) => h('img', { 'data-file': name, alt: alt || '' });
// Journal entries are plain text: split out file references, keep the rest as text.
function textWithFiles(text) {
  const out = [];
  let last = 0;
  for (const m of (text || '').matchAll(FILE_REF_RE)) {
    out.push(text.slice(last, m.index), filePlaceholder(m[2], m[1]));
    last = m.index + m[0].length;
  }
  out.push((text || '').slice(last));
  return out.filter((x) => x !== '');
}
const fileCache = new Map(); // name → Promise<{url} | {missing} | {error}>; names are content hashes, so never stale
function fileURL(name) {
  if (!fileCache.has(name)) {
    fileCache.set(name, fetch('/api/files/' + name, { headers: { Authorization: 'Bearer ' + state.token } }).then(async (res) => {
      if (res.status === 404) return { missing: true };
      if (!res.ok) throw new Error('HTTP ' + res.status);
      return { url: URL.createObjectURL(await res.blob()) };
    }).catch((ex) => { fileCache.delete(name); return { error: ex.message }; }));
  }
  return fileCache.get(name);
}
async function hydrateFile(ph) {
  const name = ph.dataset.file, alt = ph.getAttribute('alt') || '';
  const box = h('span', { class: 'file loading', title: alt || name });
  ph.replaceWith(box);
  const r = await fileURL(name);
  box.classList.remove('loading');
  if (r.missing) { box.classList.add('missing'); setKids(box, h('span', { class: 'file-missing', title: name }, '404 File Not Found', alt ? h('small', {}, alt) : null)); return; }
  if (r.error) { box.classList.add('missing'); setKids(box, h('span', { class: 'file-missing', title: name }, `Could not load file (${r.error})`)); return; }
  if (name.endsWith('.webm')) setKids(box, h('video', { src: r.url, controls: true, preload: 'metadata', title: alt || null }));
  else setKids(box, h('img', { src: r.url, alt, onclick: () => lightbox(r.url, alt) }));
}
// Full-size view over everything (also over an open dialog, which it must not replace).
function lightbox(url, alt) {
  const close = () => { lb.remove(); document.removeEventListener('keydown', onKey, true); };
  const onKey = (e) => { if (e.key === 'Escape') { e.stopPropagation(); close(); } };
  const lb = h('div', { class: 'lightbox', onclick: close }, h('img', { src: url, alt }), alt ? h('div', { class: 'hint' }, alt) : null);
  document.addEventListener('keydown', onKey, true);
  document.body.append(lb);
}
function hydrateFiles(root) {
  if (root.matches?.('img[data-file]')) hydrateFile(root);
  else for (const ph of root.querySelectorAll?.('img[data-file]') || []) hydrateFile(ph);
}
new MutationObserver((muts) => { for (const m of muts) for (const n of m.addedNodes) if (n.nodeType === 1) hydrateFiles(n); })
  .observe(document.body, { childList: true, subtree: true });

function insertAtCursor(ta, text) {
  const { selectionStart: a, selectionEnd: b, value: v } = ta;
  const pad = a > 0 && !/\s$/.test(v.slice(0, a)) ? ' ' : '';
  ta.value = v.slice(0, a) + pad + text + v.slice(b);
  ta.selectionStart = ta.selectionEnd = a + pad.length + text.length;
}
async function uploadInto(ta, list) {
  for (const f of list) {
    if (!UPLOAD_TYPES.includes(f.type)) { toast(`${f.name || 'That file'}: only png, jpg, gif, webp and webm can be attached`, true); continue; }
    // Pasted screenshots are all called image.png; a generic name reads better.
    const alt = f.name && f.name !== 'image.png' ? f.name : (f.type.startsWith('video/') ? 'video' : 'screenshot');
    const marker = `![uploading ${alt}…]()`;
    insertAtCursor(ta, marker); ta.dispatchEvent(new Event('input'));
    try {
      const res = await fetch('/api/files?name=' + encodeURIComponent(alt), { method: 'POST', headers: { Authorization: 'Bearer ' + state.token }, body: f });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || 'HTTP ' + res.status);
      if (!fileCache.has(data.name)) fileCache.set(data.name, Promise.resolve({ url: URL.createObjectURL(f) }));
      ta.value = ta.value.replace(marker, data.markdown);
      if (data.mime === 'video/webm' && !data.frames) framesSheet(f, data.name).catch((ex) => console.warn('frames sheet', ex));
    } catch (ex) {
      ta.value = ta.value.replace(marker, '');
      toast(`Upload of ${alt} failed: ${ex.message}`, true);
    }
    ta.dispatchEvent(new Event('input'));
  }
}
// Agents can't watch video: after a webm is uploaded, take frames evenly through it, lay them out
// as one stamped JPEG sheet and store it next to the video, so get_context can show it to them.
async function framesSheet(file, name) {
  const once = (el, ev) => new Promise((ok, fail) => {
    const t = setTimeout(() => fail(new Error(ev + ' timed out')), 8000);
    el.addEventListener(ev, () => { clearTimeout(t); ok(); }, { once: true });
  });
  const v = h('video', { muted: true, preload: 'auto' });
  v.muted = true; v.src = URL.createObjectURL(file);
  try {
    await once(v, 'loadedmetadata');
    let dur = v.duration;
    if (!Number.isFinite(dur)) { // recorded webm often has no duration until you seek to the end
      v.currentTime = 1e7; await once(v, 'seeked');
      dur = Number.isFinite(v.duration) ? v.duration : v.currentTime;
    }
    const n = 6, cols = 3, rows = 2;
    const fw = Math.min(640, v.videoWidth || 640), fh = Math.round(fw * (v.videoHeight || 360) / (v.videoWidth || 640));
    const c = h('canvas', { width: cols * fw, height: rows * fh });
    const g = c.getContext('2d');
    g.fillStyle = '#000'; g.fillRect(0, 0, c.width, c.height);
    for (let i = 0; i < n; i++) {
      const t = dur * (i + 0.5) / n;
      v.currentTime = t; await once(v, 'seeked');
      const x = (i % cols) * fw, y = Math.floor(i / cols) * fh;
      g.drawImage(v, x, y, fw, fh);
      const label = `${i + 1} · ${t.toFixed(1)}s / ${dur.toFixed(1)}s`;
      g.font = 'bold 16px sans-serif';
      g.fillStyle = 'rgba(0,0,0,.7)'; g.fillRect(x + 6, y + 6, g.measureText(label).width + 12, 24);
      g.fillStyle = '#fff'; g.fillText(label, x + 12, y + 24);
      g.strokeStyle = '#000'; g.strokeRect(x, y, fw, fh);
    }
    const blob = await new Promise((ok) => c.toBlob(ok, 'image/jpeg', 0.85));
    const res = await fetch(`/api/files/${name}/frames`, { method: 'POST', headers: { Authorization: 'Bearer ' + state.token }, body: blob });
    if (!res.ok) throw new Error('HTTP ' + res.status);
  } finally { URL.revokeObjectURL(v.src); }
}
// Paste, drop and an "Add files" button for a textarea, plus thumbnails of what it references.
function fileTools(ta) {
  const input = h('input', { type: 'file', multiple: true, accept: UPLOAD_TYPES.join(','), hidden: true,
    onchange: () => { uploadInto(ta, [...input.files]); input.value = ''; } });
  const preview = h('div', { class: 'file-preview' });
  let shown = '';
  const sync = () => {
    const refs = [...ta.value.matchAll(FILE_REF_RE)];
    const key = refs.map((m) => m[2]).join();
    if (key === shown) return;
    shown = key;
    setKids(preview, refs.map((m) => filePlaceholder(m[2], m[1])));
  };
  ta.addEventListener('input', sync);
  ta.addEventListener('paste', (e) => {
    const list = [...(e.clipboardData?.files || [])];
    if (list.length) { e.preventDefault(); uploadInto(ta, list); }
  });
  ta.addEventListener('dragover', (e) => { if (e.dataTransfer?.types.includes('Files')) { e.preventDefault(); ta.classList.add('drop'); } });
  ta.addEventListener('dragleave', () => ta.classList.remove('drop'));
  ta.addEventListener('drop', (e) => {
    ta.classList.remove('drop');
    const list = [...(e.dataTransfer?.files || [])];
    if (list.length) { e.preventDefault(); uploadInto(ta, list); }
  });
  setTimeout(sync);
  return h('div', { class: 'file-tools' }, preview,
    h('div', { class: 'file-row' }, h('button', { type: 'button', class: 'ghost small', onclick: () => input.click() }, 'Add files'),
      h('span', { class: 'hint' }, 'or paste / drop images and webm videos'), input));
}
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { v == null ? localStorage.removeItem(k) : localStorage.setItem(k, v); } catch { /* private mode */ } },
};
function fmtDate(iso) { const d = new Date(iso); return d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' }); }
function fmtTime(iso) { return new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }); }
function ago(iso) {
  const s = (Date.now() - new Date(iso)) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d ago`;
  return fmtDate(iso);
}
let toastTimer;
function toast(msg, isError) {
  const t = $('#toast');
  t.textContent = msg; t.className = 'toast' + (isError ? ' error' : ''); t.hidden = false;
  clearTimeout(toastTimer); toastTimer = setTimeout(() => { t.hidden = true; }, isError ? 6000 : 3000);
}
function authorName(id) { return state.authors.get(id)?.name || id; }
function authorColor(id) { return state.authors.get(id)?.color || '#999999'; }

// ---------- API ----------
class ApiError extends Error {
  constructor(status, body) { super(body?.error || `HTTP ${status}`); this.status = status; this.body = body || {}; }
}
async function api(method, path, body) {
  const res = await fetch('/api' + path, {
    method,
    headers: { Authorization: 'Bearer ' + state.token, ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (res.status === 401 && state.me) { state.me = null; logout(); throw new ApiError(401, { error: 'Please log in again' }); }
  if (res.status === 204) return null;
  const ct = res.headers.get('content-type') || '';
  const data = ct.includes('json') ? await res.json() : await res.text();
  if (!res.ok) throw new ApiError(res.status, data);
  return data;
}

// ---------- login ----------
function logout() {
  presetSeq++;
  presets = [];
  setKids($('#preset'));
  $('#preset-picker').hidden = true;
  $('#presets').hidden = true;
  store.set('mind.token', null); state.token = null;
  state.favorites = new Set(); restyle();
  showLogin();
}
function showLogin(err) {
  const input = h('input', { type: 'password', placeholder: 'mind_…', autocomplete: 'current-password' });
  const errEl = h('div', { class: 'err' }, err || '');
  const submit = async (e) => {
    e.preventDefault();
    state.token = input.value.trim();
    try { await boot(); store.set('mind.token', state.token); closeModal(); }
    catch (ex) { errEl.textContent = ex.status === 401 ? 'That token was not accepted.' : ex.message; }
  };
  openModal(h('form', { onsubmit: submit },
    h('h3', {}, 'Welcome to your mind'),
    h('p', { class: 'muted' }, 'Paste the user token that ', h('code', {}, 'mind serve'), ' printed on first run. Lost it? Run ', h('code', {}, 'mind agent rotate <your name>'), '.'),
    input, errEl,
    h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Enter'))), { locked: true });
  setTimeout(() => input.focus(), 50);
}

// ---------- modal ----------
// Only read-only dialogs may opt into backdrop dismissal to avoid losing drafts.
let modalLocked = false, modalDirty = false, reopenReader = null;
function openModal(content, { locked = false, closeOnBackdrop = false, reopen = null } = {}) {
  hidePreview();
  reopenReader = reopen;
  modalLocked = locked; modalDirty = false;
  $('#modal').onclick = closeOnBackdrop ? (e) => {
    if (e.target === e.currentTarget && !modalLocked && !modalDirty) closeModal();
  } : null;
  const body = $('#modal-body'); setKids(body, content); $('#modal').hidden = false;
}
function closeModal() { hidePreview(); reopenReader = null; $('#modal').hidden = true; setKids($('#modal-body'), ); modalLocked = false; modalDirty = false; }
$('#modal-body').addEventListener('input', () => { modalDirty = true; });
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    if (!$('#preview').hidden) { hidePreview(); return; }
    if (!$('#modal').hidden) { if (!modalLocked && !modalDirty) closeModal(); }
    else if (!$('#search-results').hidden) $('#search-results').hidden = true;
    else navigate(null);
  }
  if (e.key === '/' && document.activeElement.tagName !== 'INPUT' && document.activeElement.tagName !== 'TEXTAREA') {
    e.preventDefault(); $('#search').focus();
  }
});

// ---------- graph data ----------
// The Center: a fixed point at the origin that only projects connect to. It exists only in the
// UI (not in the database), to give the galaxy a structure instead of free-floating projects.
const CORE_ID = '__core';
const REVIEWS_ID = 'reviews';
const CORE_COLOR = '#ffe2a6';
function coreNode() {
  if (!state.core) state.core = { id: CORE_ID, type: 'core', title: 'mind', fx: 0, fy: 0, fz: 0 };
  return state.core;
}

const isFavorite = n => n.type === 'post' && state.favorites.has(n.id);
function brightness(n) {
  if (isFavorite(n)) return 1;
  if (n.type === 'core') return 1;
  const days = (Date.now() - new Date(n.activity_at)) / 86400000;
  let b = Math.max(0.22, Math.pow(0.5, days / HALF_LIFE_DAYS));
  if (n.type === 'subject') b = Math.max(b, 0.55);
  if (DIM_STATUSES.has(n.status)) b *= 0.35;
  return b;
}
// Subjects (not projects) are drawn small and unlit, so posts and projects carry the focus.
const isTopic = (n) => n.type === 'subject' && n.kind !== 'project';
const sizeScale = (n) => (isTopic(n) ? 0.5 : 1);
const hasGlow = (n) => !isTopic(n) && (n.type !== 'post' || n.status === 'active' || isFavorite(n));
function baseColor(n) {
  if (isFavorite(n)) return '#ffdf36';
  if (n.type === 'core') return CORE_COLOR;
  if (n.type === 'subject') return SUBJECT_COLORS[n.kind] || SUBJECT_COLORS.topic;
  if (n.posted_as_user && state.human) return state.human.color;
  return authorColor(n.author_id);
}
function hexToRgb(hex) {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex || ''); if (!m) return [200, 200, 200];
  const v = parseInt(m[1], 16); return [(v >> 16) & 255, (v >> 8) & 255, v & 255];
}
function rgba(hex, a) { const [r, g, b] = hexToRgb(hex); return `rgba(${r},${g},${b},${a.toFixed(3)})`; }

function matchesFilters(n, activity = false) {
  const f = state.filters;
  if (n.type === 'core') return true;
  if (!activity && state.connectionArea && !state.connectionArea.has(n.id)) return false;
  if (state.focusArea && !state.focusArea.has(n.id)) return false;
  if (!activity && state.highlight && !state.highlight.has(n.id)) return false;
  if (!activity && f.since) {
    const cutoff = Date.now() - Number(f.since) * 86400000;
    if (new Date(n.activity_at) < cutoff) return false;
  }
  if (n.type === 'subject') {
    if (f.subject && n.id !== f.subject) return false;
    return true;
  }
  const who = n.posted_as_user && state.human ? state.human.id : n.author_id;
  // Hidden if the writer is hidden, or (for posts made on the user's behalf) the user is hidden.
  if (!activity && (f.hiddenAuthors.has(n.author_id) || f.hiddenAuthors.has(who))) return false;
  if (f.hiddenKinds.has(n.kind)) return false;
  if (f.hiddenStatuses.has(n.status)) return false;
  if (f.subject && !n._subjects.has(f.subject)) return false;
  return true;
}
function nodeColor(n) {
  const a = (n._match ? 1 : 0.07) * brightness(n);
  return rgba(baseColor(n), Math.min(1, 0.15 + a * 0.85));
}
function nodeVal(n) {
  if (n.type === 'core') return 60;
  if (n.type === 'subject') return (n.kind === 'project' ? 22 : 8) + Math.min(20, n._posts * 0.8);
  return 1.6 + Math.min(4, (n.comments || 0) * 0.4) + (n.kind === 'decision' ? 1.2 : 0);
}
let hoveredStar = null, hoverTimer, fadeFrame;
let glowingLinks = [];
function activeLink(l) {
  const source = l.source.id ?? l.source, target = l.target.id ?? l.target;
  if (source !== CORE_ID && !state.nodes.get(source)?._match) return false;
  if (target !== CORE_ID && !state.nodes.get(target)?._match) return false;
  const id = hoveredStar ?? (state.connectionArea ? null : state.detail);
  return !id || id === REVIEWS_ID || source === id || target === id;
}
function linkParticles(l) {
  if (!activeLink(l)) return 0;
  if (l.rel === 'core') return state.view === '3d' ? 3 : 2;
  return state.view === '3d' && (l.rel === 'contradicts' || l.rel === 'supersedes') ? 2 : 0;
}
function refreshLinks() {
  const g = state.graph;
  if (!g) return;
  cancelAnimationFrame(fadeFrame);
  const changing = [];
  glowingLinks = [];
  for (const link of g.graphData().links) {
    const to = Number(activeLink(link));
    const from = link._light ?? to;
    const glow = hoveredStar ? to : 0;
    if (link._glow || glow) glowingLinks.push(link);
    if (from !== to || link._glow !== glow) changing.push({ link, from, to, previous: link._glow, glow });
  }
  g.linkDirectionalParticles(linkParticles);
  if (!changing.length) return;
  const start = performance.now();
  function fade(now) {
    const t = Math.max(0, Math.min(1, (now - start) / 250));
    const progress = t * t * (3 - 2 * t);
    for (const { link, from, to, previous, glow } of changing) {
      link._light = from + (to - from) * progress;
      link._glow = previous + (glow - previous) * progress;
    }
    g.linkColor(linkColor);
    if (t < 1) fadeFrame = requestAnimationFrame(fade);
    else glowingLinks = glowingLinks.filter(link => link._glow);
  }
  fadeFrame = requestAnimationFrame(fade);
}
function hoverStar(id) {
  clearTimeout(hoverTimer);
  if (hoveredStar === id) return;
  const apply = () => {
    hoveredStar = id;
    refreshLinks();
  };
  if (id) hoverTimer = setTimeout(apply, 200);
  else apply();
}
function linkColor(l) {
  const light = l._light ?? Number(activeLink(l));
  if (!light) return 'rgba(130,150,200,0.018)';
  const tint = (color, alpha) => rgba(color, 0.018 + (alpha - 0.018) * light);
  // 2D canvas lines are hairlines, so post→subject lines need more opacity there than in 3D.
  if (l.rel === 'about') return tint('#8296c8', state.view === '2d' ? 0.4 : 0.16);
  if (l.rel === 'core') return tint('#ffd68c', 0.5);
  const base = REL_COLORS[l.rel] || REL_COLORS.relates_to;
  // Subject→subject/project lines are structure, not content, so they stay in the background.
  if (l.rel === 'part_of') return tint(base, 0.5);
  return light === 1 ? base : tint(base, 1);
}
function nodeLabel(n) {
  const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
  if (n.type === 'core') { const k = state.edges.length ? [...state.nodes.values()].filter((x) => x.kind === 'project').length : 0; return `<b>The mind</b><br><small>${k} project${k === 1 ? '' : 's'} · click for your rules for agents</small>`; }
  if (n.type === 'subject') return `<b>${esc(n.title)}</b><br><small>${subjectKindLabel(n.kind)} · ${n._posts} post${n._posts === 1 ? '' : 's'}</small>`;
  const who = n.posted_as_user ? (n.verbatim ? 'you' : `you, via ${esc(authorName(n.author_id))}`) : esc(authorName(n.author_id));
  return `<b>${esc(n.title)}</b><br><small>${n.kind} · ${n.status} · ${who} · ${ago(n.activity_at)}</small>`;
}

// One non-interactive card for both canvas renderers and in-app references.
const preview = $('#preview');
let hovering = null, previewTimer, pointer = null;
function hidePreview() {
  clearTimeout(previewTimer);
  hovering = null;
  preview.hidden = true;
}
function placePreview() {
  if (!hovering) return;
  const rect = hovering.el?.getBoundingClientRect() || pointer;
  if (!rect) return;
  const gap = hovering.el ? 10 : 24;
  const above = rect.top - gap - 8, below = innerHeight - rect.bottom - gap - 8;
  preview.style.maxHeight = `${Math.max(0, above, below)}px`;
  const { offsetWidth: w, offsetHeight: height } = preview;
  const x = (rect.left + rect.right - w) / 2;
  preview.style.left = `${Math.max(8, Math.min(x, innerWidth - w - 8))}px`;
  preview.style.top = `${height <= above ? rect.top - gap - height : rect.bottom + gap}px`;
}
function showPreview(n, el = null) {
  hidePreview();
  if (!n || (!el && !pointer)) return;
  const item = hovering = { n, el };
  preview.innerHTML = nodeLabel(n);
  preview.hidden = false;
  placePreview();
  if (n.type === 'core') return;
  previewTimer = setTimeout(async () => {
    const subject = n.type === 'subject';
    try {
      const data = await api('GET', (subject ? '/subjects/' : '/posts/') + n.id);
      if (hovering !== item) return;
      const record = subject ? data.subject : data.post;
      const excerpt = text => {
        const s = (text || '').replace(/\s+/g, ' ').trim();
        return s.length > 170 ? s.slice(0, 169) + '…' : s;
      };
      const text = excerpt(subject ? record.description : record.body);
      if (text) preview.append(h('div', {}, text));
      if (record.why) preview.append(h('div', {}, 'Why: ', excerpt(record.why)));
      const refs = subject ? record.parents : record.subjects;
      if (refs?.length) preview.append(h('div', { class: 'muted' }, subject ? 'Part of: ' : 'Filed under: ', excerpt(refs.map(r => r.title).join(', '))));
    } catch (ex) {
      if (hovering !== item) return;
      preview.append(h('div', { class: 'muted' }, 'Preview unavailable: ', ex.message));
    }
    placePreview();
  }, 350);
}
const internalID = a => /^\/([ps]_[0-9a-z]+)$/.exec(a?.getAttribute('href'))?.[1];
function previewReference(e) {
  if (e.pointerType === 'touch') return;
  const el = e.target.closest('button[data-ref], a[href]');
  if (!el || el.contains(e.relatedTarget)) return;
  const n = state.nodes.get(el.dataset.ref || internalID(el));
  if (n) showPreview(n, el);
}
function leaveReference(e) {
  const el = hovering?.el;
  if (el && el.contains(e.target) && !el.contains(e.relatedTarget)) hidePreview();
}
document.addEventListener('pointerover', previewReference);
document.addEventListener('pointerout', leaveReference);
document.addEventListener('focusin', e => { if (e.target.matches(':focus-visible')) previewReference(e); });
document.addEventListener('focusout', leaveReference);
document.addEventListener('scroll', hidePreview, true);
window.addEventListener('resize', hidePreview);
$('#graph').addEventListener('pointermove', e => {
  if (e.pointerType === 'touch' || e.buttons) { pointer = null; hidePreview(); return; }
  pointer = { left: e.clientX, right: e.clientX, top: e.clientY, bottom: e.clientY };
  if (hovering && !hovering.el) placePreview();
}, true);
$('#graph').addEventListener('pointerleave', () => { pointer = null; hoverStar(null); hidePreview(); });

function applyGraph(g) {
  state.authors = new Map(g.authors.map((a) => [a.id, a]));
  state.human = g.authors.find((a) => a.is_human) || null;
  const next = new Map();
  for (const raw of g.nodes) {
    const old = state.nodes.get(raw.id);
    const n = old ? Object.assign(old, raw) : { ...raw };
    n._subjects = new Set(); n._posts = 0;
    next.set(n.id, n);
  }
  const edges = [];
  for (const e of g.edges) {
    if (!next.has(e.source) || !next.has(e.target)) continue;
    if (e.rel === 'about') { next.get(e.source)._subjects.add(e.target); next.get(e.target)._posts++; }
    edges.push({ source: e.source, target: e.target, rel: e.rel });
  }
  state.nodes = next; state.edges = edges;
  state.focus = g.focus || [];
  const due = state.focus.filter(f => f.due).length;
  $('#btn-reviews').textContent = due ? `Reviews (${due})` : 'Reviews';
  $('#btn-reviews').classList.toggle('due', due > 0);
  state.pins = g.pins || {};
  state.parents = new Map();
  for (const e of edges) {
    if (e.rel !== 'part_of') continue;
    if (!state.parents.has(e.source)) state.parents.set(e.source, []);
    state.parents.get(e.source).push(e.target);
  }
  const focusSelect = $('#f-focus'), current = focusSelect.value;
  const projects = [...new Set(state.focus.map(f => f.project))];
  setKids(focusSelect, h('option', { value: '' }, 'All work'),
    ...projects.map(id => h('option', { value: id }, 'Focus · ' + state.nodes.get(id)?.title)));
  focusSelect.disabled = !projects.length;
  if (projects.includes(current)) focusSelect.value = current;
  updateFocusArea();
  $('#empty').hidden = next.size > 0;
  refreshFilterOptions();
  render();
}

function graphData() {
  for (const n of state.nodes.values()) n._match = matchesFilters(n);
  const links = state.edges.filter((l) => !(state.filters.hideAbout && l.rel === 'about')).map((l) => ({ ...l }));
  const nodes = [...state.nodes.values()];
  const projects = nodes.filter((n) => n.type === 'subject' && n.kind === 'project');
  if (projects.length) {
    nodes.push(coreNode());
    for (const p of projects) links.push({ source: p.id, target: CORE_ID, rel: 'core' });
  }
  for (const link of links) {
    link._light = Number(activeLink(link));
    link._glow = hoveredStar ? link._light : 0;
  }
  glowingLinks = links.filter(link => link._glow);
  return { nodes, links };
}

// ---------- rendering ----------
function makeGraph() {
  const el = $('#graph');
  setKids(el, );
  let g;
  if (state.view === '3d') {
    g = Galaxy3D.ForceGraph3D({ controlType: 'orbit' })(el)
      .backgroundColor('rgba(0,0,0,0)')
      .nodeThreeObject(makeStar3D)
      .nodeThreeObjectExtend(false)
      .linkOpacity(0.5)
      .linkWidth((l) => (l.rel === 'about' ? 0 : l.rel === 'core' ? 0.45 : 0.3))
      .linkDirectionalParticleSpeed((l) => (l.rel === 'core' ? 0.00025 : 0.01))
      .linkDirectionalParticleWidth((l) => (l.rel === 'core' ? 0.64 : 1.2))
      .linkDirectionalParticleColor(linkColor);
    const buttons = g.controls().mouseButtons;
    [buttons.LEFT, buttons.RIGHT] = [buttons.RIGHT, buttons.LEFT];
  } else {
    g = ForceGraph()(el)
      .backgroundColor('rgba(0,0,0,0)')
      .nodeCanvasObject(drawNode2D)
      .autoPauseRedraw(!state.focused.size)
      .nodePointerAreaPaint((n, color, ctx) => { ctx.fillStyle = color; ctx.beginPath(); ctx.arc(n.x, n.y, radius2D(n) + 2, 0, 2 * Math.PI); ctx.fill(); })
      .linkWidth((l) => (l.rel === 'about' ? 0.4 : l.rel === 'core' ? 0.4 : 0.6))
      .linkDirectionalArrowLength((l) => (l.rel === 'about' || l.rel === 'core' ? 0 : 3))
      .linkDirectionalParticleSpeed(0.0004)
      .linkDirectionalParticleWidth(1.6)
      .linkDirectionalParticleColor(() => 'rgba(255,214,140,0.8)')
      .linkDirectionalArrowRelPos(1);
  }
  g.nodeId('id')
    .nodeVal(nodeVal)
    .nodeColor(nodeColor)
    .nodeLabel(() => '')
    .onNodeHover(n => {
      hoverStar(pointer && n ? n.id : null);
      if (pointer) showPreview(n);
    })
    .linkColor(linkColor)
    .linkDirectionalParticles(linkParticles)
    .onNodeClick(n => navigate(n.id))
    .onBackgroundClick(() => { $('#search-results').hidden = true; });
  const linkForce = g.d3Force('link');
  const defaultStrength = linkForce.strength(); // d3's degree-based default, kept for ordinary links
  linkForce.distance((l) => (l.rel === 'about' ? 30 : l.rel === 'part_of' ? 90 : l.rel === 'core' ? 170 : 50))
    .strength((l, i, all) => (l.rel === 'core' ? 0.6 : defaultStrength(l, i, all)));
  g.d3Force('charge').strength((n) => (n.type === 'core' ? -900 : n.type === 'subject' ? -160 : -25));
  state.graph = g;
  // The libraries default to the window size at page load, so size each new graph (2D/3D toggle) now.
  g.width(innerWidth).height(innerHeight);
  if (state.view === '3d') addStarfield(g.scene());
}
window.addEventListener('resize', () => { if (state.graph) state.graph.width(innerWidth).height(innerHeight); });

// ---------- 3D stars ----------
// Shared canvas textures (white, tinted per star via material colour).
const tex3D = {};
function canvasTexture(size, draw) {
  const c = document.createElement('canvas'); c.width = c.height = size;
  draw(c.getContext('2d'), size);
  const t = new Galaxy3D.THREE.CanvasTexture(c); t.colorSpace = Galaxy3D.THREE.SRGBColorSpace;
  return t;
}
function textures3D() {
  if (tex3D.glow) return tex3D;
  tex3D.glow = canvasTexture(128, (ctx, s) => {
    const g = ctx.createRadialGradient(s / 2, s / 2, 0, s / 2, s / 2, s / 2);
    g.addColorStop(0, 'rgba(255,255,255,1)'); g.addColorStop(0.18, 'rgba(255,255,255,0.55)');
    g.addColorStop(0.45, 'rgba(255,255,255,0.12)'); g.addColorStop(1, 'rgba(255,255,255,0)');
    ctx.fillStyle = g; ctx.fillRect(0, 0, s, s);
  });
  tex3D.ring = canvasTexture(128, (ctx, s) => {
    ctx.strokeStyle = 'white'; ctx.lineWidth = s * 0.07;
    ctx.beginPath(); ctx.arc(s / 2, s / 2, s * 0.4, 0, 2 * Math.PI); ctx.stroke();
  });
  tex3D.sphere = new Galaxy3D.THREE.SphereGeometry(1, 16, 12);
  // Posts are stars (as in 2D): a camera-facing sprite, so the shape reads from any angle.
  tex3D.star = canvasTexture(128, (ctx, s) => {
    ctx.fillStyle = 'white'; ctx.beginPath(); starPath(ctx, s / 2, s / 2 + s * 0.04, s * 0.48, s * 0.48 * STAR_INNER); ctx.fill();
  });
  return tex3D;
}
function labelSprite(text, scale = 1) {
  const T = Galaxy3D.THREE;
  const font = 48, pad = 12;
  const c = document.createElement('canvas'); const ctx = c.getContext('2d');
  ctx.font = `600 ${font}px system-ui, sans-serif`;
  c.width = Math.ceil(ctx.measureText(text).width) + pad * 2; c.height = font + pad * 2;
  ctx.font = `600 ${font}px system-ui, sans-serif`; ctx.textBaseline = 'middle'; ctx.textAlign = 'center';
  ctx.shadowColor = 'rgba(0,0,0,0.9)'; ctx.shadowBlur = 8;
  ctx.fillStyle = '#e6e9f5'; ctx.fillText(text, c.width / 2, c.height / 2);
  const t = new T.CanvasTexture(c); t.colorSpace = T.SRGBColorSpace;
  // sizeAttenuation=false keeps labels readable at any zoom; scale is a fraction of the viewport.
  const sp = new T.Sprite(new T.SpriteMaterial({ map: t, transparent: true, depthWrite: false, sizeAttenuation: false }));
  const h = 0.028 * scale; sp.scale.set(h * c.width / c.height, h, 1);
  sp.center.set(0.5, 1.15); // hang below the star
  sp.userData.text = text; sp.userData.scale = scale;
  return sp;
}
function starRadius(n) { return Math.cbrt(nodeVal(n)) * 2.1 * sizeScale(n); }
function makeCore3D(n) {
  const T = Galaxy3D.THREE; const tx = textures3D();
  const group = new T.Group();
  const add = (map, scale, opacity) => {
    const sp = new T.Sprite(new T.SpriteMaterial({ map, color: CORE_COLOR, blending: T.AdditiveBlending, depthWrite: false, transparent: true, opacity }));
    sp.scale.setScalar(scale); sp.raycast = () => {}; group.add(sp); return sp;
  };
  const halo = add(tx.glow, 260, 0.35); // wide, faint haze
  const glow = add(tx.glow, 90, 0.9);
  const ring = add(tx.ring, 46, 0.25);
  const core = new T.Mesh(tx.sphere, new T.MeshBasicMaterial({ color: '#fff6e0' }));
  core.scale.setScalar(7);
  group.add(core);
  n.__star = { group, core, glow, ring, halo, isCore: true };
  return group;
}
function makeStar3D(n) {
  if (n.type === 'core') return makeCore3D(n);
  const T = Galaxy3D.THREE; const tx = textures3D();
  const group = new T.Group();
  const core = n.type === 'post'
    ? new T.Sprite(new T.SpriteMaterial({ map: tx.star, transparent: true, depthWrite: false }))
    : new T.Mesh(tx.sphere, new T.MeshBasicMaterial({ transparent: true }));
  const glow = new T.Sprite(new T.SpriteMaterial({ map: tx.glow, blending: T.AdditiveBlending, depthWrite: false, transparent: true }));
  const ring = new T.Sprite(new T.SpriteMaterial({ map: tx.ring, depthWrite: false, transparent: true }));
  glow.raycast = () => {}; ring.raycast = () => {}; // halos shouldn't steal clicks from neighbours
  group.add(glow, core, ring);
  n.__star = { group, core, glow, ring, label: null };
  styleStar3D(n);
  return group;
}
function styleStar3D(n) {
  const st = n.__star; if (!st || st.isCore) return;
  const r = starRadius(n);
  const color = baseColor(n);
  const b = brightness(n);
  const vis = n._match ? 1 : 0.06;
  // A star sprite of size s has its points at 0.48·s; size it like the 2D star (outer radius 1.35·r).
  st.core.scale.setScalar(n.type === 'post' ? r * STAR_OUTER / 0.48 : r);
  st.core.material.color.set(color);
  st.core.material.opacity = Math.min(1, (0.35 + 0.65 * b) * vis);
  const focused = state.focused.has(n.id);
  st.glow.material.color.set(focused ? '#43ead4' : color);
  st.glow.material.opacity = Math.min(1, b * vis * (n.type === 'subject' ? 0.9 : 0.8));
  st.baseGlow = focused ? r * 13 : r * (n.type === 'subject' ? 7 : 6) * (0.6 + 0.4 * b);
  st.glow.scale.setScalar(st.baseGlow);
  st.glow.visible = focused || hasGlow(n);
  if (isFavorite(n)) {
    if (!st.outerGlow) {
      st.outerGlow = st.glow.clone();
      st.outerGlow.material = st.glow.material.clone();
      st.outerGlow.raycast = () => {};
      st.group.add(st.outerGlow);
    }
    st.outerGlow.visible = true;
    st.outerGlow.scale.setScalar(st.baseGlow * 2.2);
    st.outerGlow.material.opacity = 0.55 * vis;
  } else if (st.outerGlow) {
    st.outerGlow.visible = false;
  }
  const showRing = n.type === 'post' && n.posted_as_user && !n.verbatim;
  st.ring.visible = showRing;
  if (showRing) {
    st.ring.material.color.set(authorColor(n.author_id));
    st.ring.material.opacity = Math.min(1, (0.4 + 0.6 * b) * vis);
    st.ring.scale.setScalar(r * (STAR_OUTER + 0.25) / 0.4); // ring texture radius is 0.4·size; clear of the points
  }
  if (n.type === 'subject') {
    const ls = sizeScale(n);
    if (st.label && (st.label.userData.text !== n.title || st.label.userData.scale !== ls)) { st.group.remove(st.label); st.label.material.map.dispose(); st.label.material.dispose(); st.label = null; }
    if (!st.label) { st.label = labelSprite(n.title, ls); st.group.add(st.label); }
    st.label.position.set(0, -r, 0);
    st.label.material.opacity = n._match ? 0.9 : 0.1;
  }
  st.recent = focused || Date.now() - new Date(n.activity_at) < 3600000;
}
function styleAll3D() { for (const n of state.nodes.values()) styleStar3D(n); }

// A faint, static backdrop of distant stars.
function addStarfield(scene) {
  const T = Galaxy3D.THREE;
  const N = 1800, pos = new Float32Array(N * 3);
  for (let i = 0; i < N; i++) {
    const u = Math.random() * 2 - 1, th = Math.random() * 2 * Math.PI, rad = 1800 + Math.random() * 1600;
    const q = Math.sqrt(1 - u * u);
    pos.set([rad * q * Math.cos(th), rad * u, rad * q * Math.sin(th)], i * 3);
  }
  const geo = new T.BufferGeometry(); geo.setAttribute('position', new T.BufferAttribute(pos, 3));
  const pts = new T.Points(geo, new T.PointsMaterial({ color: 0x9fb0d8, size: 2.2, sizeAttenuation: false, transparent: true, opacity: 0.55, depthWrite: false }));
  pts.name = 'starfield';
  scene.add(pts);
}

// Project only hovered links onto a shared layer behind the stars, keeping widths in screen pixels.
const glowCanvas = $('#link-glow');
function drawLinkGlow() {
  if (!glowingLinks.length) {
    if (!glowCanvas.hidden) glowCanvas.hidden = true;
    return;
  }
  glowCanvas.hidden = false;
  const scale = window.devicePixelRatio;
  const w = Math.round(innerWidth * scale), h = Math.round(innerHeight * scale);
  if (glowCanvas.width !== w || glowCanvas.height !== h) {
    glowCanvas.width = w;
    glowCanvas.height = h;
  }
  const ctx = glowCanvas.getContext('2d');
  ctx.setTransform(scale, 0, 0, scale, 0, 0);
  ctx.clearRect(0, 0, innerWidth, innerHeight);
  for (const { source, target, rel, _glow } of glowingLinks) {
    if (!_glow || source.x == null || target.x == null) continue;
    const a = state.graph.graph2ScreenCoords(source.x, source.y, source.z);
    const b = state.graph.graph2ScreenCoords(target.x, target.y, target.z);
    if (a.z > 1 || b.z > 1 || a.z < -1 || b.z < -1) continue;
    ctx.strokeStyle = rel === 'about' ? '#8296c8' : rel === 'core' ? CORE_COLOR : REL_COLORS[rel] || REL_COLORS.relates_to;
    ctx.beginPath();
    ctx.moveTo(a.x, a.y);
    ctx.lineTo(b.x, b.y);
    for (const [width, opacity] of [[10, 0.055], [6, 0.12], [3, 0.2], [1.6, 0.8]]) {
      ctx.lineWidth = width;
      ctx.globalAlpha = opacity * _glow;
      ctx.stroke();
    }
  }
}

// Pulse stars written in the last hour; cheap, only touches a few sprites per frame.
(function pulse() {
  drawLinkGlow();
  if (state.view === '3d' && state.graph && document.visibilityState === 'visible') {
    const t = performance.now() / 1000;
    for (const n of state.nodes.values()) {
      const st = n.__star;
      if (st && st.recent && n._match) st.glow.scale.setScalar(st.baseGlow * (1 + 0.18 * Math.sin(t * 2.4 + (n.id.charCodeAt(5) || 0))));
    }
    const cs = state.core?.__star;
    if (cs) { cs.glow.scale.setScalar(90 * (1 + 0.06 * Math.sin(t * 0.9))); cs.halo.material.opacity = 0.3 + 0.06 * Math.sin(t * 0.6); cs.ring.material.rotation = t * 0.05; }
  }
  requestAnimationFrame(pulse);
})();

function radius2D(n) { return Math.sqrt(nodeVal(n)) * 2 * sizeScale(n); }
// Five-pointed star for posts (2D and 3D): outer radius STAR_OUTER·r, inner STAR_INNER·outer.
const STAR_OUTER = 1.35, STAR_INNER = 0.6 / 1.35;
function starPath(ctx, x, y, outer, inner) {
  for (let i = 0; i < 10; i++) {
    const rad = i % 2 ? inner : outer, ang = -Math.PI / 2 + (i * Math.PI) / 5;
    ctx[i ? 'lineTo' : 'moveTo'](x + rad * Math.cos(ang), y + rad * Math.sin(ang));
  }
  ctx.closePath();
}
function drawGlow2D(ctx, n, radius, color, opacity) {
  const glow = ctx.createRadialGradient(n.x, n.y, 0, n.x, n.y, radius);
  glow.addColorStop(0, rgba(color, opacity));
  glow.addColorStop(1, rgba(color, 0));
  ctx.fillStyle = glow;
  ctx.beginPath(); ctx.arc(n.x, n.y, radius, 0, 2 * Math.PI); ctx.fill();
}
function drawNode2D(n, ctx, scale) {
  if (!Number.isFinite(n.x) || !Number.isFinite(n.y)) return; // not laid out yet
  if (n.type === 'core') {
    const g = ctx.createRadialGradient(n.x, n.y, 0, n.x, n.y, 70);
    g.addColorStop(0, rgba(CORE_COLOR, 0.9)); g.addColorStop(0.15, rgba(CORE_COLOR, 0.45)); g.addColorStop(1, rgba(CORE_COLOR, 0));
    ctx.fillStyle = g; ctx.beginPath(); ctx.arc(n.x, n.y, 70, 0, 2 * Math.PI); ctx.fill();
    ctx.fillStyle = '#fff6e0'; ctx.beginPath(); ctx.arc(n.x, n.y, 6, 0, 2 * Math.PI); ctx.fill();
    return;
  }
  const r = radius2D(n);
  const color = baseColor(n);
  const a = (n._match ? 1 : 0.07) * brightness(n);
  if (isFavorite(n)) drawGlow2D(ctx, n, r * 6.6, color, 0.32 * a);
  if (state.focused.has(n.id)) drawGlow2D(ctx, n, r * (6 + Math.sin(performance.now() / 420)), '#43ead4', 0.85 * a);
  if (hasGlow(n)) drawGlow2D(ctx, n, r * 3.2, color, 0.55 * a);
  // core: posts are five-pointed stars so they don't read as subjects (circles)
  ctx.fillStyle = rgba(color, Math.min(1, 0.25 + a));
  ctx.beginPath();
  if (n.type === 'post') starPath(ctx, n.x, n.y, r * STAR_OUTER, r * STAR_OUTER * STAR_INNER); else ctx.arc(n.x, n.y, r, 0, 2 * Math.PI);
  ctx.fill();
  // ring: written by an agent on the user's behalf (paraphrased)
  if (n.type === 'post' && n.posted_as_user && !n.verbatim) {
    ctx.strokeStyle = rgba(authorColor(n.author_id), Math.min(1, 0.3 + a));
    ctx.lineWidth = Math.max(0.6, 1.4 / scale * 2);
    ctx.beginPath(); ctx.arc(n.x, n.y, r * STAR_OUTER + 1.6, 0, 2 * Math.PI); ctx.stroke();
  }
  if (n.type === 'subject' && n._match && scale > 0.6) {
    ctx.font = `${Math.max(3, 11 / scale)}px system-ui, sans-serif`;
    ctx.textAlign = 'center'; ctx.fillStyle = rgba('#e6e9f5', 0.8);
    ctx.fillText(n.title, n.x, n.y + r + 10 / scale);
  }
}

function render() {
  cancelAnimationFrame(fadeFrame);
  if (!state.graph) makeGraph();
  state.graph.graphData(graphData());
  // Existing 3D objects are reused across updates, so restyle them for changed status/activity.
  if (state.view === '3d') styleAll3D();
  renderPostList();
}
function restyle() {
  if (!state.graph) return;
  for (const n of state.nodes.values()) n._match = matchesFilters(n);
  // Re-assigning accessors makes the graph re-evaluate colours without re-heating the layout.
  state.graph.nodeColor(nodeColor);
  refreshLinks();
  if (state.view === '3d') { state.graph.linkDirectionalParticleColor(linkColor); styleAll3D(); }
  renderPostList();
}

let flightFrame;
function flyTo(n) {
  const g = state.graph; if (!g || n.x == null) return;
  const start = performance.now();
  // A quick Back must cancel the flight before restoring the previous camera.
  function animate(duration, move) {
    const tick = now => {
      const t = Math.max(0, Math.min(1, (now - start) / duration));
      move(t * t * (3 - 2 * t));
      if (t < 1) flightFrame = requestAnimationFrame(tick);
    };
    flightFrame = requestAnimationFrame(tick);
  }
  if (state.view === '3d') {
    const dist = n.type === 'subject' ? 160 : 90;
    const ratio = 1 + dist / Math.hypot(n.x || 1, n.y || 1, n.z || 1);
    const from = g.camera().position.clone(), target = g.controls().target.clone();
    const end = from.clone().set(n.x * ratio, n.y * ratio, n.z * ratio);
    animate(1200, t => g.cameraPosition(from.clone().lerp(end, t), target.clone().lerp(n, t)));
  } else {
    const center = g.centerAt(), zoom = g.zoom();
    animate(800, t => {
      g.zoom(zoom + (4 - zoom) * t);
      g.centerAt(center.x + (n.x - center.x) * t, center.y + (n.y - center.y) * t);
    });
  }
}

function setView(v) {
  if (state.view === v) return;
  clearTimeout(hoverTimer);
  hoveredStar = null;
  cancelAnimationFrame(flightFrame);
  state.view = v; store.set('mind.view', v);
  $('#view-3d').classList.toggle('on', v === '3d'); $('#view-2d').classList.toggle('on', v === '2d');
  state.core = null; // rebuilt for the new view
  for (const n of state.nodes.values()) { delete n.__star; delete n.x; delete n.y; delete n.z; delete n.vx; delete n.vy; delete n.vz; delete n.fx; delete n.fy; delete n.fz; }
  if (state.graph && state.graph._destructor) state.graph._destructor();
  state.graph = null; render();
}
$('#view-3d').onclick = () => setView('3d');
$('#view-2d').onclick = () => setView('2d');

async function loadGraph({ startup = false } = {}) {
  if (!startup && state.me?.is_human) loadPresets();
  const previous = state.favorites;
  const [g, refs] = await Promise.all([api('GET', '/graph'), state.me?.is_human ? api('GET', '/me/favorites') : []]);
  // Don't overwrite a star toggled while this refresh was in flight.
  if (previous === state.favorites && (refs.length !== previous.size || refs.some(ref => !previous.has(ref.id)))) {
    state.favorites = new Set(refs.map(ref => ref.id));
    restyle();
  }
  const sig = JSON.stringify([g.nodes.map((n) => [n.id, n.activity_at, n.status, n.title, n.comments]), g.edges.length, g.focus, g.pins]);
  if (sig === state.lastGraphJSON) return;
  state.lastGraphJSON = sig;
  applyGraph(g);
  // Don't redraw the open panel under the user: it would lose a half-written journal entry and
  // restart a playing video.
  const busy = [...$('#detail').querySelectorAll('textarea')].some((t) => t.value.trim()) || [...$('#detail').querySelectorAll('video')].some((v) => !v.paused);
  if (!$('#detail').hidden && state.detail && !busy) openNode(state.detail, { quiet: true });
  if (!$('#activity').hidden) loadActivity();
}

// ---------- filters ----------
function chip(label, color, on, onclick) {
  return h('span', { class: 'chip' + (on ? '' : ' off'), role: 'button', tabindex: '0', onclick, onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onclick(); } } },
    color ? h('span', { class: 'dot', style: `background:${color}` }) : null, label);
}
function toggleIn(set, v) { set.has(v) ? set.delete(v) : set.add(v); }
// Filters survive a reload; the search text and open panels don't.
const FILTERS_KEY = 'mind.filters';
const SINCE_VALUES = ['1', '7', '30', '90'];
function filterSettings() {
  const f = state.filters;
  return { hiddenAuthors: [...f.hiddenAuthors], hiddenKinds: [...f.hiddenKinds], hiddenStatuses: [...f.hiddenStatuses], subject: f.subject, since: f.since, hideAbout: f.hideAbout };
}
function saveFilters() {
  store.set(FILTERS_KEY, JSON.stringify(filterSettings()));
}
let presets = [], presetSeq = 0;
async function loadPresets(selected, restore = false) {
  const seq = ++presetSeq;
  try {
    const next = await api('GET', '/me/filters');
    if (seq !== presetSeq || !state.me?.is_human) return;
    let name = selected ?? $('#preset').value;
    if (JSON.stringify(next) !== JSON.stringify(presets) || !$('#preset').options.length) {
      presets = next;
      setKids($('#preset'), h('option', { value: '' }, '--Show all--'),
        ...presets.map(p => h('option', { value: p.name }, p.name)));
    }
    if (restore) {
      name = store.get(`mind.preset.${state.me.id}`);
      // Older browsers saved only the settings. Recover an unambiguous match.
      if (name === null && store.get(FILTERS_KEY)) {
        const f = state.filters;
        const same = (set, values) => set.size === (values?.length || 0) && (!set.size || values.every(v => set.has(v)));
        const matches = presets.filter(p => !p.focus && p.subject === f.subject && p.since === f.since &&
          p.hideAbout === f.hideAbout && p.list === $('#f-list').checked &&
          same(f.hiddenAuthors, p.hiddenAuthors) && same(f.hiddenKinds, p.hiddenKinds) && same(f.hiddenStatuses, p.hiddenStatuses));
        if (matches.length === 1 && (f.subject || f.since || f.hiddenAuthors.size || f.hiddenKinds.size || f.hiddenStatuses.size)) name = matches[0].name;
      }
      const saved = presets.find(p => p.name === name);
      if (saved) { applyPreset(saved); return; }
    }
    selectPreset(name, restore || selected !== undefined);
  } catch (ex) { toast(ex.message, true); }
}
function selectPreset(name, remember = true) {
  const picker = $('#preset'), f = state.filters;
  picker.querySelector('option:disabled')?.remove();
  picker.value = presets.some(p => p.name === name) ? name : '';
  if (remember && state.me?.is_human) store.set(`mind.preset.${state.me.id}`, picker.value);
  if (!picker.value && (f.subject || f.since || f.hiddenAuthors.size || f.hiddenKinds.size || f.hiddenStatuses.size || $('#f-focus').value)) {
    picker.append(h('option', { value: '', disabled: true, hidden: true, selected: true }, 'Custom filters'));
  }
  $('#preset-delete').disabled = !picker.value;
  picker.title = picker.selectedOptions[0]?.textContent || 'Saved filters';
}
$('#preset-save').onclick = () => {
  const input = h('input', { required: true, maxlength: 80, placeholder: 'Filter name', 'aria-label': 'Filter name' });
  const error = h('div', { class: 'err' });
  const submit = async e => {
    e.preventDefault();
    const name = input.value.trim();
    if (!name) { error.textContent = 'Enter a name.'; return; }
    if (presets.some(p => p.name === name) && !confirm(`Replace “${name}”?`)) return;
    try {
      await api('PUT', '/me/filters', { name, ...filterSettings(), focus: $('#f-focus').value, list: $('#f-list').checked });
      closeModal();
      await loadPresets(name);
    } catch (ex) { error.textContent = ex.message; }
  };
  openModal(h('form', { onsubmit: submit }, h('h3', {}, 'Save filters'), input, error,
    h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'),
      h('button', { class: 'primary', type: 'submit' }, 'Save'))));
  input.focus();
};
$('#preset-delete').onclick = async () => {
  const name = $('#preset').value;
  if (!name || !confirm(`Delete saved filters “${name}”?`)) return;
  try {
    await api('DELETE', '/me/filters?name=' + encodeURIComponent(name));
    await loadPresets('');
  } catch (ex) { toast(ex.message, true); }
};
$('#preset').onchange = (e) => {
  const p = presets.find(p => p.name === e.target.value);
  if (!p) { resetFilters(); return; }
  applyPreset(p);
};
function applyPreset(p) {
  const rebuild = state.filters.hideAbout !== p.hideAbout;
  applyFilters(p);
  $('#f-focus').value = state.focus.some(f => f.project === p.focus) ? p.focus : '';
  updateFocusArea();
  setPostList(p.list);
  store.set('mind.postList', p.list ? '1' : null);
  refreshFilterOptions();
  selectPreset(p.name);
  saveFilters();
  if (rebuild) render(); else restyle();
  if (!$('#activity').hidden) loadActivity();
}
function filtersChanged() {
  selectPreset('');
  saveFilters();
  if (!$('#activity').hidden) loadActivity();
}
function loadFilters() {
  let s = null;
  try { s = JSON.parse(store.get(FILTERS_KEY) || 'null'); } catch { /* corrupt: ignore */ }
  if (!s || typeof s !== 'object') return;
  applyFilters(s);
}
function applyFilters(s) {
  const set = (v) => new Set(Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []);
  Object.assign(state.filters, {
    hiddenAuthors: set(s.hiddenAuthors), hiddenKinds: set(s.hiddenKinds), hiddenStatuses: set(s.hiddenStatuses),
    subject: typeof s.subject === 'string' ? s.subject : '', since: SINCE_VALUES.includes(s.since) ? s.since : '', hideAbout: s.hideAbout === true,
  });
  $('#f-since').value = state.filters.since; $('#f-hide-about').checked = state.filters.hideAbout;
}
function refreshFilterOptions() {
  const f = state.filters;
  const toggle = (set, v) => () => { toggleIn(set, v); filtersChanged(); refreshFilterOptions(); restyle(); };
  setKids($('#f-authors'), ...[...state.authors.values()].filter((a) => !a.revoked).map((a) =>
    chip(a.is_human ? `${a.name} (you)` : a.name, a.color, !f.hiddenAuthors.has(a.id), toggle(f.hiddenAuthors, a.id))));
  setKids($('#f-kinds'), ...KINDS.map((k) => chip(k, null, !f.hiddenKinds.has(k), toggle(f.hiddenKinds, k))));
  setKids($('#f-statuses'), ...STATUSES.map((st) => chip(st, null, !f.hiddenStatuses.has(st), toggle(f.hiddenStatuses, st))));
  const sel = $('#f-subject');
  const subjects = [...state.nodes.values()].filter((n) => n.type === 'subject').sort((a, b) => a.title.localeCompare(b.title));
  // A saved subject that has since been deleted or merged would otherwise hide every post.
  if (f.subject && !subjects.some((s) => s.id === f.subject)) { f.subject = ''; saveFilters(); }
  setKids(sel, h('option', { value: '' }, 'All subjects'), ...subjects.map((s) => h('option', { value: s.id }, (s.kind === 'project' ? '★ ' : '') + s.title)));
  sel.value = f.subject;
}
function updateFocusArea() {
  const project = $('#f-focus').value;
  state.focused = new Set(state.focus.filter(f => !project || f.project === project).map(f => f.subject));
  state.focusArea = null;
  if (project) {
    const work = new Set(state.focused);
    for (const e of state.edges) {
      if (e.rel === 'about' && state.focused.has(e.target)) work.add(e.source);
    }
    state.focusArea = new Set([...work, project]);
    for (const e of state.edges) {
      if (work.has(e.source)) state.focusArea.add(e.target);
      if (work.has(e.target)) state.focusArea.add(e.source);
    }
  }
  if (state.view === '2d' && state.graph) state.graph.autoPauseRedraw(!state.focused.size);
}
$('#f-focus').onchange = () => { updateFocusArea(); filtersChanged(); restyle(); };
$('#f-subject').onchange = (e) => { state.filters.subject = e.target.value; filtersChanged(); restyle(); };
$('#f-since').onchange = (e) => { state.filters.since = e.target.value; filtersChanged(); restyle(); };
$('#f-hide-about').onchange = (e) => { state.filters.hideAbout = e.target.checked; selectPreset(''); saveFilters(); render(); };
function resetFilters() {
  $('#f-focus').value = ''; updateFocusArea();
  Object.assign(state.filters, { hiddenAuthors: new Set(), hiddenKinds: new Set(), hiddenStatuses: new Set(), subject: '', since: '' });
  $('#f-subject').value = ''; $('#f-since').value = '';
  filtersChanged(); refreshFilterOptions(); restyle();
}
$('#f-reset').onclick = () => {
  state.highlight = null; $('#search').value = '';
  resetFilters();
};
$('#toggle-filters').onclick = () => { $('#filters').hidden = !$('#filters').hidden; };
function setPostList(on) {
  $('#f-list').checked = on; $('#post-list').hidden = !on; $('#filters').classList.toggle('with-list', on);
}
$('#f-list').onchange = (e) => { selectPreset(''); setPostList(e.target.checked); store.set('mind.postList', e.target.checked ? '1' : null); renderPostList(); };

function projectsOf(id) {
  const out = new Set(), seen = new Set(), todo = [...(state.parents.get(id) || [])];
  while (todo.length) {
    const p = todo.pop(); if (seen.has(p)) continue; seen.add(p);
    const n = state.nodes.get(p); if (!n) continue;
    if (n.kind === 'project') out.add(p);
    todo.push(...(state.parents.get(p) || []));
  }
  return [...out];
}

// Matching posts as a list: project → subject → posts (newest first).
function renderPostList() {
  const box = $('#post-list'); if (box.hidden) return;
  const f = state.filters;
  const postsOf = new Map();
  for (const n of state.nodes.values()) {
    if (n.type !== 'post' || !n._match) continue;
    for (const s of n._subjects) { if (!postsOf.has(s)) postsOf.set(s, []); postsOf.get(s).push(n); }
  }
  for (const ps of postsOf.values()) ps.sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
  const shown = (s) => !f.subject || s.id === f.subject;
  const byTitle = (a, b) => a.title.localeCompare(b.title);
  const groups = new Map(); const other = [];
  for (const s of [...state.nodes.values()].filter((n) => isTopic(n) && postsOf.has(n.id) && shown(n)).sort(byTitle)) {
    const ps = projectsOf(s.id);
    if (!ps.length) other.push(s);
    for (const p of ps) { if (!groups.has(p)) groups.set(p, []); groups.get(p).push(s); }
  }
  const postItem = (n) => h('li', {}, refLink({ id: n.id, title: n.title }),
    h('div', { class: 'meta' }, h('span', { class: `tag kind kind-${n.kind}` }, n.kind), statusTag(n),
      authorBadge(n.author_id, n.posted_as_user, n.verbatim), h('span', { class: 'tag', title: 'created' }, fmtDate(n.created_at))));
  const postList = (ps) => h('ul', { class: 'list post-list' }, ps.map(postItem));
  const subjectBlock = (s) => h('div', { class: 'pl-subject' }, h('div', { class: 'pl-h' }, refLink({ id: s.id, title: s.title }), h('small', {}, postsOf.get(s.id).length)), postList(postsOf.get(s.id)));
  const out = [];
  const projects = [...state.nodes.values()].filter((n) => n.type === 'subject' && n.kind === 'project').sort(byTitle);
  for (const p of projects) {
    const own = shown(p) ? postsOf.get(p.id) || [] : [];
    const subs = groups.get(p.id) || [];
    if (!own.length && !subs.length) continue;
    out.push(h('section', { class: 'pl-project' }, h('h4', {}, '★ ', refLink({ id: p.id, title: p.title })), own.length ? postList(own) : null, subs.map(subjectBlock)));
  }
  if (other.length) out.push(h('section', { class: 'pl-project' }, h('h4', {}, 'Other subjects'), other.map(subjectBlock)));
  setKids(box, h('h3', {}, 'Posts'), ...(out.length ? out : [h('p', { class: 'muted' }, 'No posts match the filters.')]));
}

// ---------- search ----------
let searchTimer, searchSeq = 0;
$('#search').addEventListener('input', (e) => {
  clearTimeout(searchTimer);
  const q = e.target.value.trim();
  if (!q) { state.highlight = null; $('#search-results').hidden = true; restyle(); return; }
  searchTimer = setTimeout(() => runSearch(q), 220);
});
$('#search').addEventListener('keydown', (e) => {
  if ($('#search-results').hidden) return;
  const hits = [...document.querySelectorAll('#search-results .hit')];
  if (!hits.length) return;
  const i = hits.findIndex((x) => x.classList.contains('active'));
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    e.preventDefault();
    const j = e.key === 'ArrowDown' ? Math.min(hits.length - 1, i + 1) : Math.max(0, i - 1);
    hits.forEach((x) => x.classList.remove('active')); hits[j].classList.add('active'); hits[j].scrollIntoView({ block: 'nearest' });
  } else if (e.key === 'Enter') { e.preventDefault(); (hits[i] || hits[0]).click(); }
});
async function runSearch(q) {
  const seq = ++searchSeq;
  let hits;
  try { hits = await api('GET', '/search?q=' + encodeURIComponent(q) + '&limit=20'); } catch (ex) { toast(ex.message, true); return; }
  if (seq !== searchSeq) return;
  const ids = new Set();
  for (const hit of hits) { ids.add(hit.post_id || hit.id); }
  state.highlight = ids; restyle();
  const box = $('#search-results');
  const snippet = (s) => { // server marks matches with « »; render them safely
    const frag = document.createDocumentFragment();
    String(s || '').split(/(«[^»]*»)/).forEach((part) => {
      if (part.startsWith('«') && part.endsWith('»')) frag.append(h('mark', {}, part.slice(1, -1))); else if (part) frag.append(part);
    });
    return frag;
  };
  setKids(box, ...(hits.length ? hits.map((hit) => h('button', {
    class: 'hit', 'data-ref': hit.post_id || hit.id, onclick: () => navigate(hit.post_id || hit.id, 'Search results', { clearSearch: true }),
  }, h('div', {}, hit.type === 'subject' ? '◎ ' : hit.type === 'comment' ? '💬 ' : '', hit.title),
    h('small', {}, `${hit.type === 'comment' ? 'journal · ' : ''}${hit.kind || ''}${hit.status ? ' · ' + hit.status : ''} · `, snippet(hit.snippet)))) : [h('div', { class: 'muted', style: 'padding:8px 10px' }, 'No matches')]));
  box.hidden = false;
}

// ---------- detail panel ----------
function showPanel(id) { for (const p of ['detail', 'activity']) $('#' + p).hidden = p !== id; }
document.querySelectorAll('[data-close]').forEach(b => {
  b.onclick = () => { if (b.dataset.close === 'detail') navigate(null); else $('#' + b.dataset.close).hidden = true; };
});

// ---------- routes ----------
// The open item is in the URL (/p_…, /s_…, /center; the server serves the page for these), so
// back and forward move between items, and a copied URL opens the same item.
const routeOf = (id) => (!id ? '/' : id === CORE_ID ? '/center' : '/' + id);
function idFromPath() {
  const p = location.pathname.slice(1);
  return p === 'center' ? CORE_ID : p === REVIEWS_ID || /^[ps]_[0-9a-z]+$/.test(p) ? p : null;
}
// Only the slot number goes into browser history. Drafts and reading state stay in this page.
const visits = [{}];
const pageID = performance.timeOrigin;
let slot = 0, renderSeq = 0, flightTimer;
history.scrollRestoration = 'manual';
history.replaceState({ slot, pageID }, '');
$('#read-back').onclick = () => history.back();
$('#read-forward').onclick = () => history.forward();
$('#btn-reviews').onclick = () => navigate(REVIEWS_ID);

function readingPosition() {
  return {
    top: $('#detail').scrollTop, period: $('#detail select[aria-label="Post view"]')?.value,
    expanded: [...document.querySelectorAll('#detail details')].map(d => d.open),
    draft: $('#detail textarea')?.value,
  };
}
function rememberVisit() {
  const g = state.graph;
  const camera = !g ? null : state.view === '2d' ? { ...g.centerAt(), zoom: g.zoom() }
    : { position: g.camera().position.clone(), target: g.controls().target.clone(), up: g.camera().up.clone() };
  Object.assign(visits[slot], readingPosition(), {
    view: state.view, camera, filters: structuredClone(state.filters), focus: $('#f-focus').value,
    preset: $('#preset').value,
    filtersHidden: $('#filters').hidden, list: $('#f-list').checked, listTop: $('#post-list').scrollTop,
    search: $('#search').value, results: !$('#search-results').hidden, searchTop: $('#search-results').scrollTop,
    highlight: state.highlight, activity: !$('#activity').hidden, activityTop: $('#activity').scrollTop,
    reopen: reopenReader, modalTop: $('.modal-card').scrollTop,
  });
}
function restoreGalaxy(v) {
  const rebuild = state.filters.hideAbout !== v.filters.hideAbout;
  state.filters = structuredClone(v.filters);
  $('#f-since').value = state.filters.since;
  $('#f-hide-about').checked = state.filters.hideAbout;
  $('#f-focus').value = v.focus;
  selectPreset(v.preset);
  $('#filters').hidden = v.filtersHidden;
  setPostList(v.list);
  $('#search').value = v.search;
  state.highlight = v.highlight;
  updateFocusArea(); refreshFilterOptions(); saveFilters();
  if (state.view !== v.view) setView(v.view); else if (rebuild) render(); else restyle();
  $('#post-list').scrollTop = v.listTop;
  const c = v.camera, g = state.graph;
  if (!c || !g) return;
  if (v.view === '2d') { g.zoom(c.zoom); g.centerAt(c.x, c.y); }
  else { g.camera().up.copy(c.up); g.cameraPosition(c.position, c.target); }
}
function navigate(id, origin = '', { clearSearch = false } = {}) {
  if (id !== state.detail || (id && (reopenReader || !$('#search-results').hidden))) {
    rememberVisit();
    visits.splice(++slot, Infinity, { origin });
    history.pushState({ slot, pageID }, '', routeOf(id));
  }
  if (clearSearch) {
    $('#search').value = '';
    state.highlight = null;
    restyle();
  }
  return displayVisit(id);
}
window.addEventListener('popstate', e => {
  rememberVisit();
  slot = e.state?.slot;
  if (e.state?.pageID !== pageID || !visits[slot]) {
    visits.length = 0; visits.push({}); slot = 0;
    history.replaceState({ slot, pageID }, '');
  }
  displayVisit(idFromPath(), visits[slot]);
});
function openNode(id, { quiet } = {}) {
  if (!quiet) return navigate(id);
  if (id === state.detail && !$('#detail').hidden) return displayVisit(id, readingPosition(), true);
}
async function displayVisit(id, saved, quiet = false) {
  const seq = ++renderSeq;
  const current = () => seq === renderSeq;
  const v = visits[slot];
  if (!quiet) {
    cancelAnimationFrame(flightFrame);
    clearTimeout(flightTimer); clearTimeout(searchTimer); searchSeq++;
    hidePreview();
    if (reopenReader) closeModal();
    $('#search-results').hidden = true;
    state.detail = id;
    if (state.connectionArea) setConnectionArea(null);
    else refreshLinks();
    showPanel(id ? 'detail' : saved?.activity ? 'activity' : null);
    setKids($('#detail-body'), id ? 'Loading…' : '');
    $('#read-back').disabled = slot === 0;
    $('#read-forward').disabled = slot === visits.length - 1;
    $('#read-title').textContent = id === REVIEWS_ID ? 'Reviews' : id === CORE_ID ? 'The mind' : state.nodes.get(id)?.title || '';
    $('#read-origin').hidden = !v.origin;
    $('#read-origin').textContent = v.origin ? 'From ' + v.origin : '';
    if (saved?.view) restoreGalaxy(saved);
    else if (id) {
      const fly = () => {
        if (id === CORE_ID) state.graph?.zoomToFit(0, 60);
        else if (state.nodes.has(id)) flyTo(state.nodes.get(id));
      };
      if (saved) flightTimer = setTimeout(fly, 1500); else fly();
    }
  }
  try {
    const body = h('div');
    if (id === REVIEWS_ID) renderReviews(body);
    else if (id === CORE_ID) await renderCenter(body);
    else if (id?.startsWith('s_')) await renderSubject(id, body, saved?.period);
    else if (id) await renderPost(id, body);
    if (!current()) return;
    if (quiet) {
      const latest = readingPosition();
      if (latest.period !== saved.period) return;
      saved = latest;
    }
    if (id) {
      setKids($('#detail-body'), ...body.childNodes);
      setConnectionArea($('#detail .connections')?.area ?? null);
      $('#read-title').textContent = $('#detail .d-title')?.textContent || $('#read-title').textContent;
      document.querySelectorAll('#detail details').forEach((d, i) => { d.open = saved?.expanded?.[i] ?? d.open; });
      const draft = $('#detail textarea');
      if (draft && saved?.draft) { draft.value = saved.draft; draft.dispatchEvent(new Event('input')); }
      $('#detail').scrollTop = saved?.top || 0;
    }
    if (saved?.activity) { await loadActivity(); $('#activity').scrollTop = saved.activityTop; }
    if (saved?.results && current()) { await runSearch(saved.search); $('#search-results').scrollTop = saved.searchTop; }
    if (saved?.reopen && current() && $('#modal').hidden) {
      await saved.reopen();
      if (current()) $('.modal-card').scrollTop = saved.modalTop;
    }
  } catch (ex) {
    if (!current()) return;
    if (!quiet) setKids($('#detail-body'), h('p', { class: 'warn' }, ex.message));
    toast(ex.message, true);
  }
}
function followReference(el, id, relation) {
  let source = '';
  if (el.closest('#modal')) {
    source = $('#modal h3')?.textContent;
    if (source !== 'Favorites') source += ' · ' + $('#read-title').textContent;
  } else if (el.closest('#detail')) source = $('#read-title').textContent;
  else if (el.closest('#activity')) source = 'Activity';
  else if (el.closest('#post-list')) source = 'Post list';
  navigate(id, relation && source ? `${source} · ${relation} →` : source);
}
// In-app links (/p_…, /s_…) from markdown or linkified text open the item instead of reloading the page.
document.addEventListener('click', (e) => {
  const a = e.target.closest?.('a[href]');
  if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const id = internalID(a);
  if (!id) return;
  e.preventDefault();
  followReference(a, id, 'references');
});
function refLink(ref, relation) {
  return h('button', { class: 'link', 'data-ref': ref.id, onclick: e => followReference(e.currentTarget, ref.id, relation) }, ref.title || ref.id);
}
function authorBadge(id, postedAsUser, verbatim) {
  const a = state.authors.get(id);
  if (postedAsUser && !a?.is_human) {
    return h('span', { class: 'tag' }, h('span', { class: 'dot', style: `background:${state.human?.color || '#fff'};margin-right:5px` }),
      verbatim ? 'you' : `you, via ${a?.name || id}`);
  }
  return h('span', { class: 'tag' }, h('span', { class: 'dot', style: `background:${a?.color || '#999'};margin-right:5px` }), a?.is_human ? 'you' : (a?.name || id));
}

function favoriteButton(id, saved) {
  const button = h('button', { class: 'tag favorite', 'aria-label': 'Favorite' });
  function update() {
    button.textContent = saved ? '★ Favorited' : '☆ Favorite';
    button.title = saved ? 'Remove from favorites' : 'Add to favorites';
    button.setAttribute('aria-pressed', String(saved));
  }
  button.onclick = async () => {
    button.disabled = true;
    const result = await guard(api(saved ? 'DELETE' : 'PUT', `/me/favorites/${id}`));
    button.disabled = false;
    if (result === undefined) return;
    saved = !saved;
    state.favorites = new Set(state.favorites);
    if (saved) state.favorites.add(id); else state.favorites.delete(id);
    restyle();
    update();
  };
  update();
  return button;
}

$('#btn-favorites').onclick = async () => {
  const panel = h('div', {}, h('h3', {}, 'Favorites'), h('p', {}, 'Loading…'));
  openModal(panel, { closeOnBackdrop: true, reopen: $('#btn-favorites').onclick });
  const refs = await guard(api('GET', '/me/favorites'));
  if (!panel.isConnected) return;
  if (!refs) { closeModal(); return; }
  setKids(panel, h('h3', {}, 'Favorites'),
    refs.length ? h('ul', { class: 'list' }, refs.map(ref => {
      const link = refLink(ref);
      link.addEventListener('click', closeModal);
      return h('li', {}, link);
    })) : h('p', { class: 'muted' }, 'Open a post and choose ☆ Favorite to save it here.'),
    h('div', { class: 'actions' }, h('button', { onclick: closeModal }, 'Close')));
};

function pinDialog(post) {
  const scopes = new Set(post.subjects.flatMap(s => [s.id, ...projectsOf(s.id)]));
  const rows = [...scopes].map(id => {
    const target = state.nodes.get(id);
    const pinned = state.pins[post.id]?.includes(id);
    const button = h('button', { onclick: async () => {
      button.disabled = true;
      const result = await guard(api(pinned ? 'DELETE' : 'PUT', `/subjects/${id}/pins/${post.id}`));
      button.disabled = false;
      if (result !== undefined) { closeModal(); refreshSoon(); }
    } }, pinned ? 'Unpin' : 'Pin');
    return h('li', {}, h('span', { class: 'tag' }, target?.kind || 'subject'),
      h('span', { style: 'flex:1' }, target?.title || id), button);
  });
  openModal(h('div', {}, h('h3', {}, 'Shared pins'),
    h('p', { class: 'muted' }, 'Project pins appear at agent startup. Topic pins appear in that topic’s context. Up to five each.'),
    h('ul', { class: 'list' }, rows),
    h('div', { class: 'actions' }, h('button', { onclick: closeModal }, 'Close'))));
}

async function renderPost(id, body) {
  const data = await api('GET', '/posts/' + id);
  const { post: p, links, comments } = data;
  const titleOf = (oid) => state.nodes.get(oid)?.title || oid;
  const linkItems = links.map((l) => {
    const out = l.src_id === id;
    const other = out ? l.dst_id : l.src_id;
    const label = out ? l.rel.replace('_', ' ') : ({ supersedes: 'superseded by', refines: 'refined by', answers: 'answered by', contradicts: 'contradicts', relates_to: 'related to' }[l.rel] || l.rel);
    return h('li', {}, h('span', { class: 'rel', style: `color:${REL_COLORS[l.rel] || 'inherit'}` }, label), refLink({ id: other, title: titleOf(other) }, label),
      h('button', { class: 'link', style: 'margin-left:auto;color:var(--muted)', title: 'Remove link', onclick: async () => {
        if (!confirm('Remove this link?')) return;
        await guard(api('DELETE', '/links', { src: l.src_id, rel: l.rel, dst: l.dst_id })); refreshSoon();
      } }, '✕'));
  });
  const journal = comments.map((c) => h('div', { class: 'entry', style: `--entry-color:${c.posted_as_user ? (state.human?.color || '#fff') : authorColor(c.author_id)}` },
    h('div', { class: 'when' }, `${c.posted_as_user && !state.authors.get(c.author_id)?.is_human ? 'you, via ' : ''}${state.authors.get(c.author_id)?.is_human ? 'you' : authorName(c.author_id)} · ${fmtDate(c.created_at)} ${fmtTime(c.created_at)}`),
    linkified(h('div', { class: 'body' }, textWithFiles(c.body))),
    c.promoted_to ? h('div', { class: 'promote' }, '→ promoted to ', refLink({ id: c.promoted_to, title: titleOf(c.promoted_to) }))
      : h('button', { class: 'link promote', onclick: () => promoteDialog(c) }, 'Promote to post')));
  const commentBox = h('textarea', { placeholder: 'Add to the journal… (≤100 words)', rows: 3 });
  const counter = h('div', { class: 'hint' }, '');
  commentBox.addEventListener('input', () => {
    const n = commentBox.value.trim().split(/\s+/).filter(Boolean).length;
    counter.textContent = n ? `${n} words` : ''; counter.className = 'hint' + (n > (state.me?.word_limits?.comment?.[0] || 100) ? ' warn' : '');
  });
  setKids(body, 
    h('div', { class: 'd-title' }, p.title),
    h('div', { class: 'meta' },
      h('span', { class: `tag kind kind-${p.kind}` }, p.kind), statusTag(p),
      state.me?.is_human ? favoriteButton(id, data.favorite) : null,
      authorBadge(p.author_id, p.posted_as_user, p.verbatim), h('span', { class: 'tag' }, `v${p.version}`),
      h('span', { class: 'tag', title: `created ${fmtDate(p.created_at)}` }, ago(p.activity_at)), idTag(p.id)),
    h('div', { class: 'meta' }, ...p.subjects.map((s) => h('span', { class: 'tag' }, refLink(s, 'filed under'))),
      p.origin_project && !p.subjects.some((s) => s.id === p.origin_project)
        ? h('span', { class: 'tag', title: 'Written from a session working in this project' }, 'from ', refLink({ id: p.origin_project, title: titleOf(p.origin_project) })) : null),
    h('div', { class: 'md', html: md(p.body) }),
    p.why ? h('div', { class: 'box why' }, h('h4', { style: 'margin-top:0' }, 'Why'), h('div', { class: 'md', html: md(p.why) })) : null,
    p.reason ? h('div', { class: 'box reason' }, h('h4', { style: 'margin-top:0' }, `Reason (${p.status})`), h('div', {}, p.reason)) : null,
    h('div', { class: 'actions' },
      h('button', { onclick: () => postDialog(p, null, links.filter((l) => l.src_id === id).map((l) => ({ rel: l.rel, dst: l.dst_id, title: titleOf(l.dst_id) }))) }, 'Edit'),
      p.kind === 'issue' && p.status !== 'resolved' ? h('button', { class: 'primary', onclick: () => setStatus(p, 'resolved') }, 'Mark resolved') : null,
      p.kind === 'issue' && p.status === 'resolved' ? h('button', { onclick: () => setStatus(p, 'active') }, 'Reopen') : null,
      h('button', { onclick: () => statusDialog(p) }, 'Status…'),
      h('button', { onclick: () => attachDialog(p) }, 'Attach to subject…'),
      h('button', { onclick: () => revisionsDialog(p) }, 'History'),
      state.me?.is_human && ['active', 'parked'].includes(p.status)
        ? h('button', { onclick: () => pinDialog(p) }, state.pins[id]?.length ? `Pinned (${state.pins[id].length})` : 'Pin…') : null,
      h('button', { onclick: () => trailDialog(p) }, 'Decision trail'),
      h('button', { class: 'danger', onclick: async () => {
        if (!confirm(`Delete "${p.title}" permanently? (Consider status rejected/archived instead.)`)) return;
        await guard(api('DELETE', '/posts/' + p.id)); navigate(null); refreshSoon();
      } }, 'Delete')),
    relatedPostRow(p),
    links.length ? h('div', {}, h('h4', {}, 'Links'), h('ul', { class: 'list' }, linkItems)) : null,
    h('h4', {}, `Journal (${comments.length})`),
    comments.length ? h('div', { class: 'journal' }, journal) : h('p', { class: 'muted' }, 'No entries yet.'),
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); if (!commentBox.value.trim()) return;
      const res = await guard(api('POST', `/posts/${p.id}/comments`, { body: commentBox.value }));
      if (res) { commentBox.value = ''; warnings(res.warnings); refreshSoon(); }
    } }, commentBox, counter, fileTools(commentBox), h('div', { class: 'actions', style: 'justify-content:flex-end;margin-top:6px' }, h('button', { type: 'submit' }, 'Add entry'))),
  );
}

// A numbered rule list with edit/remove for the user. reopen re-renders the panel it sits in.
function ruleItems(rules, reopen) {
  const mine = !!state.me?.is_human;
  return rules.map((r, i) => h('li', { class: 'rule' },
    h('span', { class: 'rule-n' }, `${i + 1}`), h('div', { class: 'md', style: 'flex:1' , html: md(r.body) }),
    mine ? h('button', { class: 'link', title: 'Edit', onclick: () => ruleDialog(r, { reopen }) }, '✎') : null,
    mine ? h('button', { class: 'link', style: 'color:var(--muted)', title: 'Remove', onclick: async () => {
      if (!confirm('Remove this? Agents stop following it from their next session.')) return;
      if (await guard(api('DELETE', '/rules/' + r.id)) !== undefined) reopen();
    } }, '✕') : null));
}

// The Center's panel: the user's rules for agents, plus the built-in guide they sit on top of.
let builtinGuide = null;
async function renderCenter(body) {
  const [rules, guideMd] = await Promise.all([api('GET', '/rules'), builtinGuide ?? api('GET', '/instructions?builtin=1')]);
  builtinGuide = guideMd;
  const mine = !!state.me?.is_human;
  const items = ruleItems(rules, () => openNode(CORE_ID, { quiet: true }));
  setKids(body,
    h('div', { class: 'd-title' }, '◉ The mind'),
    h('p', { class: 'muted' }, 'How agents use the mind. Your rules reach every agent first, at the start of each session, and win over project rules and the built-in guide. Each project can add its own rules and setup on its panel.'),
    h('div', { class: 'actions' }, mine ? h('button', { class: 'primary', onclick: () => ruleDialog(null) }, '+ Rule') : h('span', { class: 'muted' }, 'Only the user can write rules.')),
    h('h4', {}, `Your rules (${rules.length})`),
    rules.length ? h('ul', { class: 'list rules' }, items) : h('p', { class: 'muted' }, 'No rules yet. Agents follow the built-in guide below. Add a rule for anything you keep having to tell them.'),
    h('details', { class: 'box' }, h('summary', {}, 'Built-in guide (read-only)'), h('div', { class: 'md', html: md(guideMd) })),
  );
}

function ruleDialog(r, { project = '', section = 'rule', reopen = () => openNode(CORE_ID, { quiet: true }) } = {}) {
  section = r?.section || section;
  const setup = section === 'setup';
  const body = h('textarea', { rows: 4, placeholder: setup ? 'e.g. Runs in Docker: ./mind.sh up rebuilds and restarts. No Go toolchain; test with docker run golang.' : 'e.g. Write posts in English, even when we talk Danish.' }, r?.body || '');
  const count = h('div', { class: 'hint' });
  const sync = () => { const n = body.value.trim().split(/\s+/).filter(Boolean).length; count.textContent = `${n} / 80 words`; count.className = 'hint' + (n > 80 ? ' warn' : ''); };
  body.oninput = sync; sync();
  const err = errBox();
  const what = setup ? 'setup note' : 'rule';
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try {
      await api(r ? 'PATCH' : 'POST', r ? '/rules/' + r.id : '/rules', r ? { body: body.value } : { body: body.value, project, section });
      closeModal(); reopen();
    } catch (ex) { showErr(err, ex); }
  } }, h('h3', {}, r ? `Edit ${what}` : setup ? 'New setup note for agents' : project ? 'New project rule for agents' : 'New rule for agents'),
  field(setup ? 'Setup' : 'Rule', body, setup
    ? 'How this project is built, run and tested on this machine. Agents in this project trust it over repo docs like CLAUDE.md.'
    : project ? 'One instruction for agents working in this project. Your global rules win if they conflict.' : 'One instruction, in markdown. Every agent reads all rules at the start of each session, so keep it short.'), count, err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, r ? 'Save' : 'Add'))));
  setTimeout(() => body.focus(), 50);
}

// A project's own rules and setup for agents (sent by orient after the user's global rules).
function projectRulesBox(s, rules) {
  const mine = !!state.me?.is_human;
  const reopen = () => openNode(s.id, { quiet: true });
  const ruleList = rules.filter((r) => r.section !== 'setup'), setupList = rules.filter((r) => r.section === 'setup');
  const part = (title, list, section, empty) => [
    h('div', { class: 'row related-row', style: 'justify-content:space-between' }, h('h4', { style: 'margin:6px 0' }, `${title} (${list.length})`),
      mine ? h('button', { class: 'link', onclick: () => ruleDialog(null, { project: s.id, section, reopen }) }, `+ ${section === 'setup' ? 'Setup' : 'Rule'}`) : null),
    list.length ? h('ul', { class: 'list rules' }, ruleItems(list, reopen)) : h('p', { class: 'muted', style: 'margin:0 0 6px' }, empty),
  ];
  return h('details', { class: 'box', open: rules.length > 0 },
    h('summary', {}, `For agents in this project (${rules.length})`),
    ...part('Rules', ruleList, 'rule', 'None. Your global rules on the Center still apply.'),
    ...part('Setup', setupList, 'setup', 'How is this project built and run here? Agents read this before repo docs.'));
}

function focusDialog(project, subject) {
  const projectSelect = h('select', { 'aria-label': 'Project' },
    ...(project ? [project] : projectsOf(subject)).map(id => h('option', { value: id }, state.nodes.get(id).title)));
  const choices = subject ? [state.nodes.get(subject)] : [...state.nodes.values()]
    .filter(n => isTopic(n) && projectsOf(n.id).includes(project)).sort((a, b) => a.title.localeCompare(b.title));
  const topics = h('select', { 'aria-label': 'Topic' }, ...choices.map(n => h('option', { value: n.id }, n.title)));
  const objective = h('input', { maxlength: 200, 'aria-label': 'Objective' });
  const review = h('input', { type: 'date', 'aria-label': 'Review date' });
  const err = errBox();
  const save = h('button', { class: 'primary', type: 'submit' }, 'Save focus');
  const remove = h('button', { type: 'button', onclick: () => submit(true) }, 'Remove focus');
  const sync = () => {
    const f = state.focus.find(x => x.project === projectSelect.value && x.subject === topics.value);
    objective.value = f?.objective || '';
    review.value = f?.review_on || '';
    remove.hidden = !f;
    save.disabled = !!f && !state.me.is_human && f.author !== state.me.id;
    remove.disabled = save.disabled;
    err.textContent = save.disabled ? 'Only the user or the original author can change this focus.' : '';
  };
  async function submit(clear) {
    try {
      await api('PUT', `/subjects/${projectSelect.value}/focus`, {
        subject: topics.value, objective: objective.value, review_on: review.value, remove: clear,
      });
      closeModal(); refreshSoon();
    } catch (ex) { showErr(err, ex); }
  }
  projectSelect.onchange = topics.onchange = sync;
  sync();
  openModal(h('form', { onsubmit: e => { e.preventDefault(); submit(false); } },
    h('h3', {}, 'Current focus'), field('Project', projectSelect), field('Topic', topics),
    field('Objective (optional)', objective), field('Review date (optional, UTC)', review, 'A reminder, not an expiration. Up to five topics per project.'),
    err, h('div', { class: 'actions' }, remove, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), save)));
}

function focusBox(s, entries) {
  const project = s.kind === 'project';
  if (project ? ![...state.nodes.values()].some(n => isTopic(n) && projectsOf(n.id).includes(s.id)) : !projectsOf(s.id).length) return null;
  return h('div', { class: 'box' },
    h('button', { class: 'link', onclick: () => focusDialog(project ? s.id : null, project ? null : s.id) },
      entries.length ? 'Manage current focus' : 'Set current focus'),
    ...entries.map(f => h('div', { class: 'box' },
      refLink(project ? { id: f.subject, title: f.title } : { id: f.project, title: state.nodes.get(f.project)?.title }),
      f.objective ? h('div', {}, f.objective) : null,
      h('div', { class: 'meta' }, h('span', { class: 'tag' },
        f.user_set ? (f.author === state.me.id ? 'Set by you' : 'Set by the user') : `Set by agent ${f.set_by}`), f.review_on
        ? h('span', { class: f.due ? 'warn' : 'muted' }, `${f.due ? 'Review due' : 'Review'} · ${f.review_on}`) : null,
      h('button', { class: 'link', onclick: () => focusDialog(f.project, f.subject) }, 'Edit')))));
}

function renderReviews(body) {
  const dated = state.focus.filter(f => f.review_on).sort((a, b) => a.review_on.localeCompare(b.review_on));
  setKids(body, h('div', { class: 'd-title' }, 'Reviews'),
    h('p', { class: 'muted' }, 'Current focus across projects. Dates are UTC reminders, not expiration dates.'));
  if (!dated.length) body.append(h('p', {}, 'No reviews scheduled. Set a review date in Current focus to see it here.'));
  for (const due of [true, false]) {
    const group = dated.filter(f => !!f.due === due);
    if (!group.length) continue;
    body.append(h('h4', {}, `${due ? 'Due now' : 'Upcoming'} (${group.length})`));
    for (const f of group) body.append(h('div', { class: 'box' },
      h('div', { class: due ? 'warn' : 'muted' }, f.review_on, ' · ', state.nodes.get(f.project)?.title || f.project),
      refLink({ id: f.subject, title: f.title }), f.objective ? h('p', {}, f.objective) : null,
      h('div', { class: 'meta' }, f.author === state.me.id ? 'Set by you' : `Set by ${f.user_set ? 'the user' : 'agent ' + f.set_by}`,
        h('button', { class: 'link', onclick: () => focusDialog(f.project, f.subject) }, 'Edit focus'))));
  }
}

function setConnectionArea(area) {
  if (area === state.connectionArea || (!area && !state.connectionArea)) return;
  state.connectionArea = area;
  restyle();
}

function projectConnections(project) {
  const memberships = new Map(), groups = new Map();
  const area = new Set([project]);
  for (const n of state.nodes.values()) {
    if (n.type !== 'subject') continue;
    const ids = new Set(projectsOf(n.id));
    if (n.kind === 'project') ids.add(n.id);
    memberships.set(n.id, ids);
  }
  function add(other, entry) {
    if (!groups.has(other)) groups.set(other, []);
    groups.get(other).push(entry);
    area.add(other);
    area.add(entry.source);
    if (entry.target) area.add(entry.target);
  }
  for (const n of state.nodes.values()) {
    if (n.type === 'post') {
      const ids = new Set();
      for (const subject of n._subjects) {
        for (const id of memberships.get(subject)) ids.add(id);
      }
      memberships.set(n.id, ids);
    }
    const ids = memberships.get(n.id);
    if (!ids?.has(project) || n.kind === 'project') continue;
    for (const other of ids) {
      if (other !== project) add(other, { source: n.id });
    }
  }
  for (const edge of state.edges) {
    if (edge.rel === 'about' || edge.rel === 'part_of') continue;
    const from = memberships.get(edge.source), to = memberships.get(edge.target);
    const others = new Set();
    if (from.has(project)) for (const id of to) others.add(id);
    if (to.has(project)) for (const id of from) others.add(id);
    others.delete(project);
    for (const other of others) add(other, edge);
  }
  const box = h('div', { class: 'connections' });
  box.area = area;
  if (!groups.size) box.append(h('p', { class: 'muted' }, 'No shared subjects, posts or cross-project links.'));
  const node = id => state.nodes.get(id);
  for (const id of [...groups.keys()].sort((a, b) => node(a).title.localeCompare(node(b).title))) {
    const rows = groups.get(id);
    box.append(h('h4', { class: 'group-h' }, refLink(node(id)), ` (${rows.length})`),
      h('ul', { class: 'list' }, rows.map(({ source, rel, target }) => target
        ? h('li', {}, refLink(node(source)), h('span', { class: 'muted' }, ` ${rel.replace('_', ' ')} `), refLink(node(target)))
        : h('li', {}, h('span', { class: 'tag' }, `Shared ${node(source).type}`), refLink(node(source))))));
  }
  return box;
}

async function renderSubject(id, body, initialPeriod) {
  const path = `/subjects/${id}/context?split_closed=true&comments=false`;
  const [info, ctx, rules] = await Promise.all([api('GET', '/subjects/' + id), api('GET', path + '&per_section=200'), api('GET', '/rules?project=' + id)]);
  const s = info.subject;
  const posts = h('div');
  function showPosts(bundle) {
    const origin = p => bundle.origins?.[p.origin_project];
    const section = (title, posts, total) => posts.length ? h('div', {}, h('h4', { class: 'group-h' }, `${title} (${posts.length}${total > posts.length ? ' of ' + total : ''})`),
    h('ul', { class: 'list' }, posts.map((p) => h('li', {}, h('span', { class: 'dot', style: `background:${p.posted_as_user ? state.human?.color : authorColor(p.author_id)}` }),
      refLink({ id: p.id, title: p.title }),
      origin(p) ? h('span', { class: 'tag' }, 'from ', refLink({ id: p.origin_project, title: origin(p) })) : null,
      p.status !== 'active' || p.kind === 'issue' ? statusTag(p, { style: 'margin-left:auto' }) : null)))) : null;
    const totals = bundle.totals;
    setKids(posts,
      bundle.from_other ? h('p', { class: 'muted' }, 'Posts filed here or under sub-subjects, written from another project.') : null,
      bundle.since ? h('p', { class: 'muted' }, 'Recent activity including sub-subjects, grouped by current status and kind.') : null,
      section('Shared pins', bundle.pins || [], 0),
      section('External context', bundle.external, totals.external),
      section('Decisions', bundle.decisions, totals.decision),
      section('Open issues', bundle.open_issues, totals.issue),
      section('Conclusions', bundle.conclusions, totals.conclusion),
      section('Open questions', bundle.open_questions, totals.question),
      section('Ideas', bundle.ideas, totals.idea),
      section('Summaries', bundle.summaries, totals.summary),
      section('Closed', bundle.closed || [], totals.closed),
      Object.keys(totals).length || bundle.pins?.length ? null : h('p', { class: 'muted' }, bundle.from_other ? 'No posts with another recorded origin.' : bundle.since ? 'No post activity in this period.' :
        info.children.length ? 'No posts directly on this subject. Its posts live in the sub-subjects listed above.' : 'No posts yet.'));
  }
  showPosts(ctx);
  const period = h('select', { 'aria-label': 'Post view' },
    h('option', { value: '' }, 'Direct posts'),
    s.kind === 'project' ? h('option', { value: 'other' }, 'From other projects') : null,
    s.kind === 'project' ? h('option', { value: 'connections' }, 'Connections') : null,
    ...['24h', '7d', '30d'].map(v => h('option', { value: v }, `Catch up · ${v}`)));
  let shown = '';
  period.onchange = async () => {
    if (period.value === 'connections') {
      const box = projectConnections(id);
      setKids(posts, box);
      shown = period.value;
      if (period.isConnected) setConnectionArea(box.area);
      return;
    }
    period.disabled = true;
    const filter = period.value === 'other' ? '&from_other=true&per_section=200' : '&since=' + period.value;
    const next = period.value ? await guard(api('GET', path + filter)) : ctx;
    period.disabled = false;
    if (!next) { period.value = shown; return; }
    shown = period.value;
    showPosts(next);
    if (period.isConnected) setConnectionArea(null);
  };
  if (initialPeriod) { period.value = initialPeriod; await period.onchange(); }
  setKids(body,
    h('div', { class: 'd-title' }, (s.kind === 'project' ? '★ ' : '◎ ') + s.name),
    h('div', { class: 'meta' }, h('span', { class: 'tag kind' }, subjectKindLabel(s.kind)), h('span', { class: 'tag' }, s.total_posts > s.post_count ? `${s.post_count} posts (${s.total_posts} incl. sub-subjects)` : `${s.post_count} posts`),
      h('span', { class: 'tag' }, ago(s.activity_at)), authorBadge(s.created_by), idTag(s.id),
      s.flagged_distinct ? h('span', { class: 'tag flag', title: 'An agent created this although it resembled an existing subject' }, 'check: possible duplicate') : null),
    s.description ? h('div', { class: 'md', html: md(s.description) }) : null,
    s.aliases.length ? h('p', { class: 'muted' }, 'Also known as: ' + s.aliases.join(', ')) : null,
    s.parents.length ? h('p', {}, 'Part of: ', ...s.parents.flatMap((r, i) => [i ? ', ' : '', refLink(r, 'part of')])) : null,
    info.children.length ? h('p', {}, 'Contains: ', ...info.children.flatMap((r, i) => [i ? ', ' : '', refLink(r, 'contains')])) : null,
    info.related.length ? h('p', {}, 'Related: ', ...info.related.flatMap((r, i) => [i ? ', ' : '', refLink(r, 'related to')])) : null,
    h('div', { class: 'actions' },
      h('button', { class: 'primary', onclick: () => postDialog(null, s) }, '+ Post here'),
      h('button', { onclick: () => subjectDialog(s) }, 'Edit'),
      h('button', { onclick: () => subjectDialog(null, s) }, '+ Sub-subject'),
      h('button', { onclick: () => mergeDialog(s) }, 'Merge into…'),
      s.flagged_distinct ? h('button', { onclick: async () => { await guard(api('PATCH', '/subjects/' + s.id, { clear_flag: true })); refreshSoon(); } }, 'Not a duplicate') : null,
      h('button', { class: 'danger', onclick: async () => {
        if (!confirm(`Delete subject "${s.name}"?`)) return;
        if (await guard(api('DELETE', '/subjects/' + s.id)) !== undefined) { navigate(null); refreshSoon(); }
      } }, 'Delete')),
    focusBox(s, ctx.focus || []),
    s.kind === 'project' || rules.length ? projectRulesBox(s, rules) : null,
    ctx.open_contradictions.length ? h('div', { class: 'box reason' }, h('h4', { style: 'margin-top:0' }, 'Open contradictions'),
      h('ul', { class: 'list' }, ctx.open_contradictions.map((c) => h('li', {}, refLink(c.a), h('span', { class: 'muted' }, ' vs '), refLink(c.b))))) : null,
    period, posts,
  );
}

// ---------- dialogs ----------
async function guard(promise) {
  try { return await promise; } catch (ex) { toast(ex.message, true); return undefined; }
}
function warnings(ws) { if (ws && ws.length) toast(ws.join('; '), false); }
let refreshTimer;
function refreshSoon() { clearTimeout(refreshTimer); refreshTimer = setTimeout(() => { state.lastGraphJSON = ''; loadGraph(); }, 150); }
function field(label, el, hint) { return h('div', {}, h('label', {}, label), el, hint ? h('div', { class: 'hint' }, hint) : null); }
function errBox() { return h('div', { class: 'err' }); }
function showErr(box, ex) {
  let msg = ex.message;
  if (ex.body?.details?.candidates) msg += '\nCandidates: ' + ex.body.details.candidates.map((c) => `${c.name} (${c.why}, ${c.score})`).join(', ');
  box.textContent = msg;
}
function subjectsList() { return [...state.nodes.values()].filter((n) => n.type === 'subject').sort((a, b) => a.title.localeCompare(b.title)); }

// subject picker with chips + suggestions
function subjectPicker(initial = []) {
  const chosen = new Map(initial.map((r) => [r.id, r.title]));
  const chips = h('div', { class: 'chips' });
  const input = h('input', { placeholder: 'Type to find a subject…' });
  const sugg = h('div', { class: 'sugg', hidden: true });
  const draw = () => setKids(chips, ...[...chosen].map(([id, t]) => chip(t + ' ✕', null, true, () => { chosen.delete(id); draw(); })));
  input.addEventListener('input', () => {
    const q = input.value.trim().toLowerCase();
    if (!q) { sugg.hidden = true; return; }
    const hits = subjectsList().filter((s) => s.title.toLowerCase().includes(q) && !chosen.has(s.id)).slice(0, 8);
    setKids(sugg, ...hits.map((s) => h('button', { type: 'button', onclick: () => { chosen.set(s.id, s.title); input.value = ''; sugg.hidden = true; draw(); } }, s.title)));
    sugg.hidden = hits.length === 0;
  });
  draw();
  return { el: h('div', { class: 'picker' }, chips, input, sugg), ids: () => [...chosen.keys()] };
}

// Link editor for the post dialog: pick a relation, then search the user's own posts.
// Agent posts are left out on purpose, so the list stays short and recognisable.
const REL_NAMES = ['relates_to', 'refines', 'contradicts', 'supersedes', 'answers'];
const REL_HINT = 'supersedes marks the target superseded; answers marks a target question answered, or a target issue resolved.';
function isUsersPost(n) { return n.type === 'post' && !!state.authors.get(n.author_id)?.is_human; }

// A suggested kind for a new post that has relation rel to post p. It stays editable in the dialog.
function relatedKind(rel, p) {
  if (rel === 'answers') return 'decision';
  if ((rel === 'refines' || rel === 'supersedes') && p.kind !== 'summary') return p.kind;
  return 'idea';
}
// "New post that [rel] this post": opens the post dialog with the link, subjects and a kind prefilled.
function relatedPostRow(p) {
  const rels = REL_NAMES.filter((r) => r !== 'answers' || p.kind === 'question' || p.kind === 'issue');
  const rel = h('select', {}, rels.map((r) => h('option', { value: r }, r.replace('_', ' '))));
  return h('div', { class: 'row related-row' }, h('span', { class: 'muted' }, 'New post that'), rel, h('span', { class: 'muted' }, 'this post'),
    h('button', { type: 'button', onclick: () => postDialog(null, null, [], {
      kind: relatedKind(rel.value, p), subjects: p.subjects, links: [{ rel: rel.value, dst: p.id, title: p.title }],
    }) }, '+ Create post'));
}
function linkEditor(selfId, existing = [], preset = []) {
  // existing: [{rel, dst, title}] outgoing links already saved; pending holds new ones (preset ones start there).
  const kept = new Map(existing.map((l) => [`${l.rel}|${l.dst}`, l]));
  const pending = new Map(preset.map((l) => [`${l.rel}|${l.dst}`, l]));
  const list = h('ul', { class: 'list' });
  const rel = h('select', {}, REL_NAMES.map((r) => h('option', { value: r }, r.replace('_', ' '))));
  const reason = h('input', { placeholder: 'Reason (optional, saved to the superseded post)', hidden: true });
  const input = h('input', { placeholder: 'Type to find one of your posts…' });
  const sugg = h('div', { class: 'sugg', hidden: true });
  const relLabel = (r) => h('span', { class: 'rel', style: `color:${REL_COLORS[r] || 'inherit'}` }, r.replace('_', ' '));
  const draw = () => setKids(list,
    ...[...kept.values()].map((l) => h('li', {}, relLabel(l.rel), h('span', {}, l.title),
      h('button', { type: 'button', class: 'link', style: 'margin-left:auto;color:var(--muted)', title: 'Remove link', onclick: () => { kept.delete(`${l.rel}|${l.dst}`); draw(); } }, '✕'))),
    ...[...pending.values()].map((l) => h('li', {}, relLabel(l.rel), h('span', {}, l.title), h('span', { class: 'tag' }, 'new'),
      h('button', { type: 'button', class: 'link', style: 'margin-left:auto;color:var(--muted)', title: 'Remove link', onclick: () => { pending.delete(`${l.rel}|${l.dst}`); draw(); } }, '✕'))));
  rel.onchange = () => { reason.hidden = rel.value !== 'supersedes'; };
  input.addEventListener('input', () => {
    const q = input.value.trim().toLowerCase();
    if (!q) { sugg.hidden = true; return; }
    const hits = [...state.nodes.values()]
      .filter((n) => isUsersPost(n) && n.id !== selfId && n.title.toLowerCase().includes(q) && !kept.has(`${rel.value}|${n.id}`) && !pending.has(`${rel.value}|${n.id}`))
      .sort((a, b) => new Date(b.activity_at) - new Date(a.activity_at)).slice(0, 8);
    setKids(sugg, ...(hits.length ? hits.map((n) => h('button', { type: 'button', onclick: () => {
      pending.set(`${rel.value}|${n.id}`, { rel: rel.value, dst: n.id, title: n.title, reason: rel.value === 'supersedes' ? reason.value.trim() : '' });
      input.value = ''; reason.value = ''; sugg.hidden = true; draw();
    } }, n.title, h('span', { class: 'muted' }, ` (${n.kind})`))) : [h('div', { class: 'hint', style: 'padding:6px 10px' }, 'None of your posts match.')]));
    sugg.hidden = false;
  });
  draw();
  return {
    el: h('div', {}, list, h('div', { class: 'row', style: 'margin-top:6px' }, rel, h('div', { class: 'picker', style: 'flex:2' }, input, sugg)), reason),
    // Applies the changes once the post exists. Returns error messages for links the server refused.
    async save(srcId) {
      const errs = [];
      for (const l of existing) {
        if (!kept.has(`${l.rel}|${l.dst}`)) {
          try { await api('DELETE', '/links', { src: srcId, rel: l.rel, dst: l.dst }); } catch (ex) { errs.push(`remove ${l.title}: ${ex.message}`); }
        }
      }
      for (const l of pending.values()) {
        try { await api('POST', '/links', { src: srcId, rel: l.rel, dst: l.dst, reason: l.reason || undefined }); } catch (ex) { errs.push(`${l.rel.replace('_', ' ')} ${l.title}: ${ex.message}`); }
      }
      return errs;
    },
  };
}

// opts (new posts only): { kind, subjects: [{id, title}], links: [{rel, dst, title}] } to prefill, e.g. a related post.
function postDialog(p, inSubject, existingLinks = [], opts = {}) {
  const editing = !!p;
  const kind = h('select', {}, KINDS.map((k) => h('option', { value: k, selected: (p?.kind || opts.kind) === k }, k)));
  const title = h('input', { value: p?.title || '', maxlength: 140 });
  const body = h('textarea', { rows: 6 }, p?.body || '');
  const why = h('textarea', { rows: 3 }, p?.why || '');
  const picker = subjectPicker(p ? p.subjects : opts.subjects || (inSubject ? [{ id: inSubject.id, title: inSubject.name }] : []));
  const links = linkEditor(p?.id, existingLinks, opts.links);
  const count = h('div', { class: 'hint' });
  const whyWrap = field('Why', why, 'Required for decisions and conclusions. Doesn\'t count toward the word limit.');
  const sync = () => {
    whyWrap.hidden = !['decision', 'conclusion'].includes(kind.value) && !why.value;
    const n = (title.value + ' ' + body.value).trim().split(/\s+/).filter(Boolean).length;
    const lim = state.me?.word_limits || {};
    const soft = (kind.value === 'summary' ? lim.summary : lim.post)?.[0] || 500;
    count.textContent = `${n} / ${soft} words`; count.className = 'hint' + (n > soft ? ' warn' : '');
  };
  kind.onchange = sync; body.oninput = sync; title.oninput = sync; sync();
  const err = errBox();
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try {
      let res;
      if (editing) {
        const cur = new Set(p.subjects.map((s) => s.id)); const next = new Set(picker.ids());
        const add = [...next].filter((x) => !cur.has(x)), remove = [...cur].filter((x) => !next.has(x));
        const changed = kind.value !== p.kind || title.value !== p.title || body.value !== (p.body || '') || why.value !== (p.why || '') || add.length || remove.length;
        // Link-only edits don't touch the post, so they don't add a revision.
        res = changed ? await api('PATCH', '/posts/' + p.id, { version: p.version, kind: kind.value, title: title.value, body: body.value, why: why.value,
          add_subjects: add, remove_subjects: remove }) : { post: p };
      } else {
        res = await api('POST', '/posts', { kind: kind.value, title: title.value, body: body.value, why: why.value, subjects: picker.ids() });
      }
      const linkErrs = await links.save(res.post.id);
      closeModal(); warnings(res.warnings);
      if (linkErrs.length) toast('Post saved, but some links failed: ' + linkErrs.join('; '), true);
      if (res.similar?.length) toast('Similar posts exist: ' + res.similar.map((s) => s.title).join(', '));
      refreshSoon(); openNode(res.post.id);
    } catch (ex) {
      if (ex.body?.code === 'version_conflict') showErr(err, { message: 'Someone (maybe an agent) edited this post meanwhile. Close and reopen it to see their change.' });
      else showErr(err, ex);
    }
  } },
  h('h3', {}, editing ? 'Edit post' : 'New post'),
  h('div', { class: 'row' }, field('Kind', kind), h('div', { style: 'flex:2' }, field('Title', title))),
  field('Body (markdown)', body), count, fileTools(body), whyWrap,
  field('Subjects', picker.el, 'At least one.'),
  field('Links', links.el, REL_HINT),
  err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, editing ? 'Save' : 'Create'))));
  setTimeout(() => title.focus(), 50);
}

async function setStatus(p, status) {
  if (await guard(api('PATCH', '/posts/' + p.id, { version: p.version, status })) !== undefined) refreshSoon();
}

function statusDialog(p) {
  const status = h('select', {}, STATUSES.map((s) => h('option', { value: s, selected: p.status === s }, s)));
  const reason = h('textarea', { rows: 3, placeholder: 'Why? (required for rejected and superseded; saved to the journal)' }, '');
  const err = errBox();
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    const body = { version: p.version, status: status.value };
    if (reason.value.trim()) body.reason = reason.value;
    try { await api('PATCH', '/posts/' + p.id, body); closeModal(); refreshSoon(); } catch (ex) { showErr(err, ex); }
  } }, h('h3', {}, 'Change status'), field('Status', status), field('Reason', reason), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Save'))));
}

function attachDialog(p) {
  const picker = subjectPicker([]);
  const err = errBox();
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try { await api('PATCH', '/posts/' + p.id, { version: p.version, add_subjects: picker.ids() }); closeModal(); refreshSoon(); } catch (ex) { showErr(err, ex); }
  } }, h('h3', {}, 'Attach to subjects'), h('p', { class: 'muted' }, 'Reuse this post in another subject or project.'), field('Subjects', picker.el), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Attach'))));
}

async function trailDialog(p) {
  const panel = h('div', { class: 'trail' }, h('h3', {}, 'Decision trail'),
    h('div', { class: 'muted' }, 'Loading links…'));
  openModal(panel, { closeOnBackdrop: true, reopen: () => trailDialog({ id: p.id }) });
  const trail = await guard(api('GET', `/posts/${p.id}?trail=true`));
  if (!panel.isConnected) return;
  if (!trail) { closeModal(); return; }
  const posts = new Map(trail.posts.map(post => [post.id, post]));
  const direct = link => link.src === p.id || link.dst === p.id;
  const neighbors = new Set(trail.links.filter(direct).flatMap(l => [l.src, l.dst]));
  const open = post => {
    const button = refLink(post);
    button.addEventListener('click', closeModal);
    return button;
  };
  const inverse = { answers: 'Answered by', refines: 'Refined by', supersedes: 'Superseded by', contradicts: 'Contradicts' };
  const card = post => {
    const links = trail.links.filter(l => l.src === post.id || l.dst === post.id);
    return h('div', { class: 'box' },
      post.id === p.id ? h('strong', {}, post.title) : open(post),
      h('div', { class: 'meta' }, h('span', { class: 'tag' }, post.kind),
        h('span', { class: `tag status-${post.status}` }, post.status),
        post.project ? h('span', { class: 'muted' }, 'From ' + post.project) : null),
      post.why ? h('p', {}, h('b', {}, 'Why: '), post.why) : null,
      post.reason ? h('p', {}, h('b', {}, 'Reason: '), post.reason) : null,
      ...links.map(l => {
        const out = l.src === post.id;
        const other = posts.get(out ? l.dst : l.src);
        const label = out ? l.rel[0].toUpperCase() + l.rel.slice(1) : inverse[l.rel];
        return h('div', { class: 'trail-edge' },
          h('span', { class: 'rel', style: `color:${REL_COLORS[l.rel]}` }, label),
          other?.id === p.id ? 'this post' : other ? open(other) : 'Post no longer available');
      }));
  };
  const linked = trail.posts.slice(1);
  const further = linked.filter(post => !neighbors.has(post.id));
  setKids(panel, h('h3', {}, 'Decision trail'), card(posts.get(p.id)),
    trail.links.length ? h('h4', {}, 'Direct links') : h('p', { class: 'muted' },
      'No decision links yet. Add an answer, refinement, supersession or contradiction to start a trail.'),
    ...linked.filter(post => neighbors.has(post.id)).map(card),
    further.length ? h('h4', {}, 'Two links away') : null, ...further.map(card),
    trail.truncated ? h('p', { class: 'muted' }, `Showing ${trail.links.length} links. Open a linked post to continue.`) : null,
    h('div', { class: 'actions' }, h('button', { onclick: closeModal }, 'Close')));
}

async function revisionsDialog(p) {
  const seq = renderSeq;
  const revs = await guard(api('GET', `/posts/${p.id}/revisions`)); if (!revs) return;
  if (seq !== renderSeq || !$('#modal').hidden) return;
  openModal(h('div', {}, h('h3', {}, 'History'),
    ...revs.map((r) => h('div', { class: 'box' },
      h('div', { class: 'meta' }, h('span', { class: 'tag' }, 'v' + r.version), h('span', { class: 'tag' }, r.kind), h('span', { class: `tag status-${r.status}` }, r.status),
        authorBadge(r.editor_id), h('span', { class: 'tag' }, `${fmtDate(r.created_at)} ${fmtTime(r.created_at)}`)),
      h('b', {}, r.title), h('div', { class: 'md', html: md(r.body) }), r.why ? h('div', { class: 'muted' }, 'Why: ' + r.why) : null)),
    h('div', { class: 'actions' }, h('button', { onclick: closeModal }, 'Close'))), { closeOnBackdrop: true, reopen: () => revisionsDialog({ id: p.id }) });
}

function promoteDialog(c) {
  const kind = h('select', {}, KINDS.map((k) => h('option', { value: k }, k)));
  const title = h('input', { maxlength: 140 });
  const why = h('textarea', { rows: 2 });
  const err = errBox();
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try { const res = await api('POST', `/comments/${c.id}/promote`, { kind: kind.value, title: title.value, why: why.value }); closeModal(); refreshSoon(); openNode(res.post.id); } catch (ex) { showErr(err, ex); }
  } }, h('h3', {}, 'Promote journal entry'), h('blockquote', { class: 'muted' }, c.body),
  h('div', { class: 'row' }, field('Kind', kind), h('div', { style: 'flex:2' }, field('Title', title))), field('Why (decisions/conclusions)', why), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Promote'))));
  setTimeout(() => title.focus(), 50);
}

function subjectDialog(s, parent) {
  const editing = !!s;
  const name = h('input', { value: s?.name || '' });
  const kind = h('select', {}, ['topic', 'project'].map((k) => h('option', { value: k, selected: (s?.kind || 'topic') === k }, subjectKindLabel(k))));
  const desc = h('textarea', { rows: 3 }, s?.description || '');
  const aliases = h('input', { value: (s?.aliases || []).join(', '), placeholder: 'comma separated' });
  const picker = subjectPicker(s ? s.parents : parent ? [{ id: parent.id, title: parent.name }] : []);
  const cands = h('div', { class: 'cands' });
  const err = errBox();
  let distinct = [];
  let matchTimer;
  if (!editing) name.addEventListener('input', () => {
    clearTimeout(matchTimer); distinct = [];
    matchTimer = setTimeout(async () => {
      const q = name.value.trim(); if (!q) { setKids(cands, ); return; }
      const r = await guard(api('GET', '/subjects/match?q=' + encodeURIComponent(q))); if (!r) return;
      const strong = r.candidates.filter((c) => c.score >= 0.6);
      setKids(cands, ...(strong.length ? [h('div', { class: 'hint warn' }, 'Similar subjects already exist. Open one instead?'),
        ...strong.map((c) => h('button', { type: 'button', class: 'link', onclick: () => { closeModal(); openNode(c.id); } }, `${c.name} (${c.why})`))] : []));
    }, 250);
  });
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    const list = aliases.value.split(',').map((x) => x.trim()).filter(Boolean);
    try {
      let res;
      if (editing) {
        const curA = new Set(s.aliases); const nextA = new Set(list);
        const curP = new Set(s.parents.map((p) => p.id)); const nextP = new Set(picker.ids());
        res = await api('PATCH', '/subjects/' + s.id, { name: name.value, kind: kind.value, description: desc.value,
          add_aliases: [...nextA].filter((x) => !curA.has(x)), remove_aliases: [...curA].filter((x) => !nextA.has(x)),
          add_parents: [...nextP].filter((x) => !curP.has(x)), remove_parents: [...curP].filter((x) => !nextP.has(x)) });
      } else {
        res = await api('POST', '/subjects', { name: name.value, kind: kind.value, description: desc.value, aliases: list, parents: picker.ids(), distinct_from: distinct });
      }
      closeModal(); refreshSoon(); openNode(res.id);
    } catch (ex) {
      showErr(err, ex);
      if (ex.body?.code === 'duplicate_subject') {
        const strong = ex.body.details.candidates.filter((c) => c.score >= 0.8 && c.score < 1);
        if (strong.length) {
          distinct = strong.map((c) => c.id);
          err.append(h('div', { class: 'hint' }, 'If it really is a different thing, press Create again to confirm.'));
        }
      }
    }
  } },
  h('h3', {}, editing ? 'Edit subject' : 'New subject'),
  h('div', { class: 'row' }, h('div', { style: 'flex:2' }, field('Name', name)), field('Kind', kind)), cands,
  field('Description', desc), field('Aliases', aliases, 'Other names for the same thing, e.g. "feline" for Cat.'),
  field('Part of', picker.el, 'Parent subjects, e.g. the project this belongs to.'), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, editing ? 'Save' : 'Create'))));
  setTimeout(() => name.focus(), 50);
}

function mergeDialog(s) {
  const target = h('select', {}, subjectsList().filter((x) => x.id !== s.id).map((x) => h('option', { value: x.id }, x.title)));
  const err = errBox();
  openModal(h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try { const res = await api('POST', '/subjects/merge', { source: s.id, target: target.value }); closeModal(); refreshSoon(); openNode(res.id); } catch (ex) { showErr(err, ex); }
  } }, h('h3', {}, `Merge "${s.name}" into…`), h('p', { class: 'muted' }, `Posts, aliases and links move over; "${s.name}" becomes an alias.`), field('Target subject', target), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: closeModal }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Merge'))));
}

$('#btn-new-post').onclick = () => {
  const cur = state.detail && state.detail.startsWith('s_') ? state.nodes.get(state.detail) : null;
  if (subjectsList().length === 0) { toast('Create a subject first: every post belongs to at least one.'); subjectDialog(); return; }
  postDialog(null, cur ? { id: cur.id, name: cur.title } : null);
};
$('#btn-new-subject').onclick = () => subjectDialog();

// ---------- activity ----------
$('#btn-activity').onclick = () => { if ($('#activity').hidden) { navigate(null); showPanel('activity'); loadActivity(); } else $('#activity').hidden = true; };
document.querySelectorAll('#activity [data-since]').forEach((b) => {
  b.onclick = () => {
    state.activitySince = b.dataset.since;
    document.querySelectorAll('#activity [data-since]').forEach((x) => x.classList.toggle('on', x === b)); loadActivity();
  };
});
let activitySeq = 0;
async function loadActivity() {
  const seq = ++activitySeq;
  const f = state.filters;
  const scoped = !!(state.focusArea || f.subject || f.hiddenKinds.size || f.hiddenStatuses.size);
  const targets = scoped ? [...state.nodes.values()].filter(n => matchesFilters(n, true)).map(n => n.id) : undefined;
  const filtered = scoped || f.hiddenAuthors.size > 0;
  const label = $('#activity-filter');
  label.hidden = !filtered && !f.since;
  label.textContent = ['Filters applied', f.since && $('#f-since').selectedOptions[0].textContent].filter(Boolean).join(' · ');
  $('#activity .seg').hidden = !!f.since;
  const path = '/activity?since=' + (f.since ? f.since + 'd' : state.activitySince);
  let items, flagged;
  try {
    [items, flagged] = await Promise.all([
      filtered ? api('POST', path, { targets, hiddenAuthors: [...f.hiddenAuthors] }) : api('GET', path),
      api('GET', '/subjects?flagged=true'),
    ]);
  } catch (ex) {
    if (seq === activitySeq) {
      setKids($('#activity-list'), h('p', { class: 'err' }, ex.message));
      setKids($('#flagged'));
    }
    return;
  }
  if (seq !== activitySeq) return;
  if (scoped) flagged = flagged.filter(s => targets.includes(s.id));
  setKids($('#flagged'), ...(flagged.length ? [h('div', { class: 'box', style: 'border-color:rgba(255,210,122,.4)' },
    h('h4', { style: 'margin-top:0' }, 'Subjects to check (possible duplicates)'),
    h('ul', { class: 'list' }, flagged.map((s) => h('li', {}, refLink({ id: s.id, title: s.name })))))] : []));
  const verb = { created: 'created', edited: 'edited', status: 'changed status of', commented: 'commented on', linked: 'linked' };
  let day = '';
  const out = [];
  for (const it of items) {
    const d = fmtDate(it.at);
    if (d !== day) { day = d; out.push(h('div', { class: 'day' }, d)); }
    const a = state.authors.get(it.author_id);
    const target = it.post_id || (it.type === 'subject' ? it.id : null);
    out.push(h('div', { class: 'act' }, h('span', { class: 'dot', style: `background:${a?.color || '#999'}` }),
      h('div', { class: 'what' },
        h('div', {}, h('b', {}, a?.is_human ? 'You' : (a?.name || '?')), ` ${verb[it.action] || it.action} ${it.type === 'subject' ? 'subject ' : ''}`,
          target ? refLink({ id: target, title: it.type === 'link' ? (state.nodes.get(it.post_id)?.title || it.title) : it.title }) : it.title,
          it.flagged ? h('span', { class: 'tag flag', style: 'margin-left:6px' }, 'check') : null),
        it.detail ? h('small', {}, it.detail) : null),
      h('time', {}, fmtTime(it.at))));
  }
  setKids($('#activity-list'), ...(out.length ? out : [h('p', { class: 'muted' }, filtered ? 'No matching activity in this period.' : 'Nothing written in this period.')]));
}

// ---------- boot ----------
async function boot() {
  state.me = await api('GET', '/me');
  $('#btn-favorites').hidden = !state.me.is_human;
  $('#presets').hidden = !state.me.is_human;
  $('#preset-picker').hidden = !state.me.is_human;
  await loadGraph({ startup: true });
  if (state.me.is_human) await loadPresets(undefined, true);
  displayVisit(idFromPath(), visits[slot]);
}
(async function start() {
  loadFilters();
  setPostList(store.get('mind.postList') === '1');
  const v = store.get('mind.view'); if (v === '2d') { state.view = '2d'; $('#view-3d').classList.remove('on'); $('#view-2d').classList.add('on'); }
  state.token = store.get('mind.token');
  if (!state.token) { showLogin(); } else {
    try { await boot(); } catch (ex) { if (ex.status !== 401) showLogin(ex.message); }
  }
  // Live updates: agents write while you watch.
  setInterval(() => { if (state.token && document.visibilityState === 'visible' && $('#modal').hidden) loadGraph().catch(() => {}); }, 15000);
})();
