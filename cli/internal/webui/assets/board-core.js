// ReqBoard UI Module 1/6: shared state, helpers, markdown/HTML sanitization, top bar
'use strict';

const UI_STATE_KEY = 'reqboard.uiState';
const THEME_STORAGE_KEY = 'reqboard.theme';
const THEME_DEFAULT = 'light';
let hostEmbedSshHost = null;

function hostNormalizeSshHost(value) {
  let host = String(value == null ? '' : value).trim();
  if (/^remote-ssh-discovered:/i.test(host)) {
    host = host.slice('remote-ssh-discovered:'.length).trim();
  } else if (/^remote-ssh:/i.test(host)) {
    host = host.slice('remote-ssh:'.length).trim();
  }
  return host;
}

function normalizeTheme(value) {
  const v = String(value || '').trim().toLowerCase();
  return v === 'light' || v === 'dark' ? v : '';
}

function resolveInitialTheme() {
  let queryTheme = '';
  try {
    queryTheme = normalizeTheme(new URLSearchParams(window.location.search).get('theme'));
  } catch {
    queryTheme = '';
  }
  if (queryTheme) {
    return queryTheme;
  }
  try {
    const stored = normalizeTheme(window.localStorage ? window.localStorage.getItem(THEME_STORAGE_KEY) : '');
    if (stored) {
      return stored;
    }
  } catch {
    // ignore storage failures
  }
  return THEME_DEFAULT;
}

function applyTheme(theme) {
  const next = normalizeTheme(theme) || THEME_DEFAULT;
  if (document.documentElement) {
    document.documentElement.setAttribute('data-theme', next);
  }
  if (document.body) {
    document.body.classList.toggle('vscode-light', next === 'light');
    document.body.classList.toggle('vscode-dark', next === 'dark');
  }
  return next;
}

function setTheme(theme, options) {
  const next = applyTheme(theme);
  if (!options || options.persist !== false) {
    try {
      if (window.localStorage) {
        window.localStorage.setItem(THEME_STORAGE_KEY, next);
      }
    } catch {
      // ignore storage failures
    }
  }
  return next;
}

function initTheme() {
  applyTheme(resolveInitialTheme());
}

if (document.body) {
  initTheme();
} else {
  document.addEventListener('DOMContentLoaded', initTheme, { once: true });
}

window.addEventListener('message', (event) => {
  const msg = event && event.data;
  if (!msg || typeof msg !== 'object') {
    return;
  }
  if (event.origin && event.origin !== window.location.origin) {
    return;
  }
  if (msg.type === 'reqboard.theme') {
    const next = normalizeTheme(msg.theme);
    if (!next) {
      return;
    }
    setTheme(next);
    return;
  }
  if (msg.type === 'reqboard.sshHost') {
    if (msg.sshHost === undefined && msg.ssh_host === undefined) {
      return;
    }
    hostEmbedSshHost = hostNormalizeSshHost(msg.sshHost !== undefined ? msg.sshHost : msg.ssh_host);
  }
});
const vscode = {
  getState() {
    try {
      const raw = window.localStorage ? window.localStorage.getItem(UI_STATE_KEY) : null;
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  },
  setState(next) {
    try {
      if (window.localStorage) {
        window.localStorage.setItem(UI_STATE_KEY, JSON.stringify(next || {}));
      }
    } catch {
      // ignore storage failures (private mode / quota)
    }
  },
  postMessage(msg) {
    handleHostMessage(msg);
  },
};
const NODE_W = 230;
const NODE_H = 120;

const DOCK_STORAGE_KEY = 'reqboard.dockCollapsed';

function readDockCollapsed() {
  try {
    if (!window.localStorage) {
      return true;
    }
    const raw = window.localStorage.getItem(DOCK_STORAGE_KEY);
    if (raw === '0' || raw === 'false') {
      return false;
    }
    return true;
  } catch {
    return true;
  }
}

function persistDockCollapsed(collapsed) {
  try {
    if (window.localStorage) {
      window.localStorage.setItem(DOCK_STORAGE_KEY, collapsed ? '1' : '0');
    }
  } catch {
    // ignore storage failures
  }
}

const savedUiState = (typeof vscode.getState === 'function' ? vscode.getState() : null) || {};
const state = {
  snap: null,
  selectedNode: null,
  selectedAnchor: null,
  view: { scale: 1, tx: 0, ty: 0, initialized: false },
  drag: null,
  pan: null,
  connect: null,
  popup: null,
  bucketOpen: { orphan: true, todelete: true, broken: false, other: false },
  fileGroupOpen: {},
  repoGroupOpen: {},
  helperGroupOpen: {},
  dockHidden: readDockCollapsed(),
  dockFilter: 'all',
  dockType: 'all',
  hoverExternal: null,
  hoverAnchorLinkedNodes: [],
  hoverPeek: { savedView: null, activeKind: null, activeId: null, enterTimer: null, leaveTimer: null },
  selectedExternal: null,
  redlineOpen: false,
  humanInboxOpen: false,
  dagWarningsOpen: false,
  dagSearch: '',
  showExternalCanvas: false,
  anchorLinkedNodes: [],
  anchorBarClosed: false,
  diffSearch: '',
  diffFilterOpen: false,
  diffCoreOnly: !!savedUiState.diffCoreOnly,
  nodeSymbolQueue: [],
  activeSource: 'p',
  pendingSource: null,
  sourceScroll: {},
  prdCollapsed: !!savedUiState.prdCollapsed,
  diffCollapsed: !!savedUiState.diffCollapsed,
};
let justDragged = false;
let toastTimer = null;

const $ = (id) => document.getElementById(id);

function persistUiState() {
  if (typeof vscode.setState === 'function') {
    vscode.setState({
      prdCollapsed: !!state.prdCollapsed,
      diffCollapsed: !!state.diffCollapsed,
      diffCoreOnly: !!state.diffCoreOnly,
    });
  }
}

function applyPaneCollapse() {
  const cols = $('columns');
  const prd = $('prd-pane');
  const diff = $('diff-pane');
  if (cols) {
    cols.classList.toggle('prd-collapsed', !!state.prdCollapsed);
    cols.classList.toggle('diff-collapsed', !!state.diffCollapsed);
  }
  if (prd) {
    prd.classList.toggle('collapsed', !!state.prdCollapsed);
  }
  if (diff) {
    diff.classList.toggle('collapsed', !!state.diffCollapsed);
  }
  if (state.snap && state.view.initialized) {
    applyTransform();
  }
}

function setPaneCollapsed(side, collapsed) {
  if (side === 'prd') {
    state.prdCollapsed = !!collapsed;
  } else if (side === 'diff') {
    state.diffCollapsed = !!collapsed;
  }
  persistUiState();
  applyPaneCollapse();
}

function post(msg) {
  vscode.postMessage(msg);
}
window.__reqboardPost = post;

function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

function findNode(id) {
  if (!state.snap || !id) {
    return null;
  }
  return (state.snap.dag.nodes || []).find((n) => n.id === id) || null;
}

function findEdge(id) {
  if (!state.snap || !id) {
    return null;
  }
  return (state.snap.dag.edges || []).find((e) => e.id === id) || null;
}

function allNodes() {
  return (state.snap && state.snap.dag && state.snap.dag.nodes) || [];
}

function allEdges() {
  return (state.snap && state.snap.dag && state.snap.dag.edges) || [];
}

function allSources() {
  return (state.snap && Array.isArray(state.snap.sources)) ? state.snap.sources : [];
}

function sourceMeta(id) {
  return allSources().find((s) => s.id === id) || null;
}

function sourcePrefix(anchor) {
  const s = String(anchor || '');
  const i = s.indexOf(':');
  return i > 0 ? s.slice(0, i) : '';
}

function isSourceAnchor(anchor) {
  const prefix = sourcePrefix(anchor);
  return prefix !== '' && prefix !== 'p';
}

function isPrerequisiteNode(n) {
  return !!n && (n.scope === 'external' || n.scope === 'collaborator' || n.scope === 'todo');
}

function isTodoNode(n) {
  return !!n && n.scope === 'todo';
}

function todoKind(n) {
  const tags = (n && n.tags) || [];
  for (const kind of ['ddl', 'gateway', 'flag']) {
    if (tags.some((t) => String(t).toLowerCase().trim() === kind)) {
      return kind;
    }
  }
  return 'other';
}

function todoKindLabel(n) {
  return ({
    ddl: 'DDL',
    gateway: '网关',
    flag: 'Flag',
    other: 'TODO',
  })[todoKind(n)] || 'TODO';
}

function isMainNode(n) {
  return !!n && (n.scope === 'mine' || n.status === 'proposed');
}

function kindLabel(kind) {
  return ({
    ddl: 'DDL',
    gateway: 'Gateway',
    flag: 'Flag',
    other: 'Other',
  })[kind] || kind || 'Other';
}

function dispatchKindLabel(kind) {
  return ({
    sync_bindings: '同步绑定归属',
    cleanup_debris: '清理废弃残留',
    fix_review: '修复审查批注',
    refresh_stale: '复核过期节点',
    implement: '实现节点',
    verify: '执行验收',
    resolve_mocks: '销 Mock',
    fast_review: '快速审查',
    auto_done: '自动完结',
  })[kind] || kind || '任务';
}

function bindingsFor(id) {
  return (state.snap && state.snap.bindings ? state.snap.bindings : []).filter((b) => b.node_id === id);
}

function selectValue(el, fallback) {
  if (!el) {
    return fallback;
  }
  const idx = typeof el.selectedIndex === 'number' ? el.selectedIndex : -1;
  if (idx >= 0 && el.options && el.options[idx]) {
    const picked = String(el.options[idx].value || el.options[idx].textContent || '');
    if (picked) {
      return picked;
    }
  }
  if (typeof el.value === 'string' && el.value) {
    return el.value;
  }
  return fallback;
}

function isTypingTarget(el) {
  if (!el) {
    return false;
  }
  const tag = String(el.tagName || '').toLowerCase();
  return tag === 'input' || tag === 'textarea' || tag === 'select' || !!el.isContentEditable;
}

function blockingIndegree(dag, id) {
  const edges = (dag && dag.edges) || [];
  return edges.filter((e) => e.to === id && (e.kind === 'hard' || e.kind === 'mocked' || e.kind === 'stale')).length;
}

function dockNodes() {
  return allNodes().filter((n) => isPrerequisiteNode(n) && n.status !== 'deprecated');
}

function visibleNodes() {
  return allNodes().filter((n) => state.showExternalCanvas || isMainNode(n));
}

function isCanvasNodeId(id) {
  return visibleNodes().some((n) => n.id === id);
}

function canvasNode(id) {
  const n = findNode(id);
  return n && isMainNode(n) && isCanvasNodeId(n.id) ? n : null;
}

function prerequisiteInEdges(nodeId) {
  return allEdges().filter((e) => {
    if (e.to !== nodeId) {
      return false;
    }
    return isPrerequisiteNode(findNode(e.from));
  });
}

function downstreamOfPrerequisite(extId) {
  return allEdges().filter((e) => {
    if (e.from !== extId) {
      return false;
    }
    const to = findNode(e.to);
    return !!to && isMainNode(to);
  });
}

function shortLabel(title) {
  const s = String(title || '').replace(/\s+/g, '');
  return s.length > 6 ? s.slice(0, 6) : s;
}

function activeExternal() {
  return state.selectedExternal || state.hoverExternal || null;
}

function coverageClass(cov) {
  switch (cov) {
    case 'covered': return 'cov-covered';
    case 'ignored': return 'cov-ignored';
    case 'out_of_scope': return 'cov-redline';
    case 'unmapped': return 'cov-unmapped';
    default: return 'cov-heading';
  }
}

function scopeLabel(s) {
  return ({
    mine: '我方',
    collaborator: '协作',
    external: '外部',
    todo: '待办',
    out_of_scope: '红线',
  })[s] || s || '';
}

function statusLabel(s) {
  return ({
    pending: '待开发',
    in_progress: '开发中',
    mocked: 'Mock中',
    implemented: '已实现',
    changes_requested: '待修改',
    reviewed: '已审过',
    done: '已完结',
    proposed: '范围待确认',
    deprecated: '已废弃',
  })[s] || s || '';
}

function stripHashes(text) {
  return String(text || '').replace(/^#+\s*/, '');
}

function selEsc(value) {
  return String(value == null ? '' : value).replace(/["\\]/g, '\\$&');
}

function scrollIntoViewSafe(el, opts) {
  if (el && typeof el.scrollIntoView === 'function') {
    el.scrollIntoView(opts);
  }
}

function clampScale(scale) {
  return Math.max(0.08, Math.min(2.6, Number(scale) || 0));
}

function pulseElement(el, cls) {
  if (!el) {
    return;
  }
  const klass = cls || 'locate-pulse';
  el.classList.remove(klass);
  void el.offsetWidth;
  el.classList.add(klass);
  setTimeout(() => el.classList.remove(klass), 1200);
}

function resolveImageUri(rawSrc) {
  const src = String(rawSrc || '').trim();
  if (!src) {
    return '';
  }
  if (/^data:image\//i.test(src)) {
    return src;
  }
  const map = (state.snap && state.snap._imageUris) || {};
  return map[src] || '';
}

function renderImageMarkup(rawSrc, rawAlt, rawName) {
  const uri = resolveImageUri(rawSrc);
  const label = String(rawName || rawAlt || '').trim() || String(rawSrc || '').split('/').pop() || '图片';
  const alt = String(rawAlt || '').trim();
  if (uri) {
    const cap = alt ? `<figcaption class="prd-img-cap">${esc(alt)}</figcaption>` : '';
    return `<figure class="prd-img-wrap"><img class="prd-img" src="${esc(uri)}" alt="${esc(alt || label)}" title="点击放大查看">${cap}</figure>`;
  }
  const shortAlt = alt && alt !== label ? (alt.length > 72 ? alt.slice(0, 72) + '…' : alt) : '';
  return `<span class="prd-img-chip" title="${esc(alt || label)}"><span class="prd-img-ico">🖼️</span><span class="prd-img-name">${esc(label)}</span>${shortAlt ? `<span class="prd-img-alt">${esc(shortAlt)}</span>` : ''}</span>`;
}

function inlineMD(text) {
  const normalized = String(text || '')
    .replace(/&amp;/g, '&')
    .replace(/&quot;/g, '"');
  let s = esc(normalized);
  s = s.replace(/&lt;br\s*\/?&gt;/gi, '<br>');
  const slots = [];
  const stash = (html) => {
    slots.push(html);
    return '\u0000' + (slots.length - 1) + '\u0000';
  };
  s = s.replace(/`([^`]+)`/g, (_m, code) => stash(`<code>${code}</code>`));
  s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)(?:\s+&quot;[^&]*&quot;)?\)/g, (_m, alt, src) =>
    stash(renderImageMarkup(src, alt, '')));
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, (_m, label, url) =>
    stash(`<a class="prd-link" href="${url}" title="${url}">${label}</a>`));
  s = s.replace(/\\([~_*\-\[\]])/g, '$1');
  s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>');
  s = s.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>');
  s = s.replace(/\u0000(\d+)\u0000/g, (_m, i) => slots[Number(i)]);
  return s.replace(/\n/g, '<br>');
}

function htmlAttr(attrStr, name) {
  const re = new RegExp(`\\b${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)')`, 'i');
  const m = re.exec(attrStr || '');
  return m ? (m[1] !== undefined ? m[1] : m[2]) : '';
}

function renderSafeHTML(raw) {
  const stripped = String(raw || '').replace(/<(script|style|iframe|object|embed)\b[^>]*>[\s\S]*?<\/\1>/gi, '');
  const allowed = new Set([
    'table', 'thead', 'tbody', 'tr', 'th', 'td',
    'ol', 'ul', 'li', 'b', 'strong', 'i', 'em', 'del', 's',
    'code', 'pre', 'p', 'br', 'blockquote', 'hr',
  ]);
  const voidTags = new Set(['br', 'hr']);
  const re = /<(\/?)([a-zA-Z][a-zA-Z0-9_-]*)([^>]*)>/g;
  let out = '';
  let last = 0;
  let m;
  while ((m = re.exec(stripped)) !== null) {
    if (m.index > last) {
      out += inlineMD(stripped.slice(last, m.index));
    }
    last = re.lastIndex;
    const closing = m[1] === '/';
    const tag = m[2].toLowerCase();
    const attrs = m[3] || '';
    if (tag === 'cite') {
      if (!closing) {
        const uname = htmlAttr(attrs, 'user-name') || htmlAttr(attrs, 'name');
        if (uname) {
          out += `<span class="prd-mention">@${esc(uname)}</span>`;
        }
      }
      continue;
    }
    if (tag === 'img') {
      if (!closing) {
        out += renderImageMarkup(htmlAttr(attrs, 'src'), htmlAttr(attrs, 'alt'), htmlAttr(attrs, 'name'));
      }
      continue;
    }
    if (tag === 'whiteboard') {
      if (!closing) {
        const tok = htmlAttr(attrs, 'token');
        out += `<span class="prd-img-chip" title="${esc(tok || '嵌入式画板')}"><span class="prd-img-ico">🧩</span><span class="prd-img-name">画板${tok ? ' ' + esc(tok.slice(0, 8)) : ''}</span></span>`;
      }
      continue;
    }
    if (tag === 'callout') {
      out += closing ? '</div>' : '<div class="prd-callout">';
      continue;
    }
    if (tag === 'comment') {
      out += closing ? '</div>' : '<div class="prd-comment"><span class="prd-comment-tag">💬 评论</span>';
      continue;
    }
    if (tag === 'quote') {
      out += closing ? '</div>' : '<div class="prd-comment-quote">';
      continue;
    }
    if (tag === 'msg') {
      if (closing) {
        out += '</div>';
      } else {
        const author = htmlAttr(attrs, 'user-name') || htmlAttr(attrs, 'author');
        out += `<div class="prd-comment-msg">${author ? `<span class="prd-mention">@${esc(author)}</span> ` : ''}`;
      }
      continue;
    }
    if (!allowed.has(tag)) {
      continue;
    }
    if (closing) {
      if (!voidTags.has(tag)) {
        out += tag === 'table' ? '</table></div>' : `</${tag}>`;
      }
      continue;
    }
    if (tag === 'table') {
      out += '<div class="prd-html-table-wrap"><table class="prd-html-table">';
      continue;
    }
    if (tag === 'th' || tag === 'td') {
      let aOut = '';
      const cs = Number(htmlAttr(attrs, 'colspan'));
      const rs = Number(htmlAttr(attrs, 'rowspan'));
      if (cs > 1 && cs <= 20) {
        aOut += ` colspan="${cs}"`;
      }
      if (rs > 1 && rs <= 50) {
        aOut += ` rowspan="${rs}"`;
      }
      out += `<${tag}${aOut}>`;
      continue;
    }
    out += `<${tag}>`;
  }
  if (last < stripped.length) {
    out += inlineMD(stripped.slice(last));
  }
  return out;
}

function renderRichBlock(text) {
  const raw = String(text || '');
  const trimmed = raw.trim();
  if (/^(-{3,}|\*{3,}|_{3,})$/.test(trimmed)) {
    return '<hr class="prd-hr">';
  }
  const titleM = /^<title[^>]*>([\s\S]*?)<\/title>$/i.exec(trimmed);
  if (titleM) {
    return `<div class="prd-heading lvl1">${renderSafeHTML(titleM[1])}</div>`;
  }
  if (/<(?:table|thead|tbody|tr|td|th|ol|ul|li|cite|img|comment|quote|msg|callout|whiteboard|b|strong|del|s|blockquote)\b/i.test(raw)) {
    return `<div class="prd-rich">${renderSafeHTML(raw)}</div>`;
  }
  const lines = raw.split('\n');
  if (lines.every((l) => !l.trim() || l.trim().startsWith('>'))) {
    const inner = lines.map((l) => l.replace(/^\s*>\s?/, '')).join('\n');
    return `<div class="prd-callout">${inlineMD(inner)}</div>`;
  }
  return `<div>${inlineMD(raw)}</div>`;
}

function showToast(message, level) {
  const el = $('toast');
  el.textContent = String(message || '');
  el.className = 'toast ' + (level || 'info');
  el.classList.remove('hidden');
  if (toastTimer) {
    clearTimeout(toastTimer);
  }
  toastTimer = setTimeout(() => {
    el.classList.add('hidden');
  }, level === 'error' ? 9000 : 3500);
}

function closePopup() {
  if (typeof state.popupCleanup === 'function') {
    try {
      state.popupCleanup();
    } catch {
      // ignore cleanup errors
    }
    state.popupCleanup = null;
  }
  if (state.popup) {
    state.popup.remove();
    state.popup = null;
  }
}

function positionPopup(popup, x, y) {
  const w = 340;
  const left = Math.max(8, Math.min(x, window.innerWidth - w - 12));
  popup.style.left = left + 'px';
  popup.style.top = Math.max(8, y) + 'px';
  const h = popup.offsetHeight || 220;
  popup.style.top = Math.max(8, Math.min(y, window.innerHeight - h - 12)) + 'px';
}

/* ---------------- top bar ---------------- */

function renderTop() {
  const snap = state.snap;
  const nodes = snap.dag.nodes || [];
  const mineActive = nodes.filter((n) => n.scope === 'mine' && n.status !== 'deprecated' && n.status !== 'proposed');
  const done = mineActive.filter((n) => n.status === 'done').length;
  const impl = mineActive.filter((n) => n.status === 'implemented' || n.status === 'reviewed').length;
  const running = mineActive.filter((n) => n.status === 'in_progress' || n.status === 'mocked').length;
  const stale = nodes.filter((n) => n.stale && n.status !== 'deprecated').length;
  const orch = snap.orchestrator || {};
  const isRunning = orch.state === 'running';
  const orchLight = $('orch-light');
  const orchState = $('orch-state');
  const orchSession = $('orch-session');
  if (orchLight) {
    orchLight.className = 'light ' + (isRunning ? 'on' : 'off');
  }
  if (orchState) {
    orchState.textContent = isRunning ? '推进中' : '已停机';
  }
  if (orchSession) {
    orchSession.textContent = orch.session_id ? `会话 ${String(orch.session_id).slice(0, 10)}…` : '暂无会话';
  }
  let stats = `我方 ${done}/${mineActive.length} 已完结`;
  if (impl > 0) {
    stats += ` · ${impl} 已实现`;
  }
  stats += ` · ${running} 进行中 · ${stale} 需重核`;
  const srcCount = allSources().length;
  if (srcCount) {
    stats += ` · ${srcCount} 补充来源`;
  }
  const dp = snap.dispatch || {};
  if (dp.status === 'QUIESCENT') {
    const b = dp.blocked || {};
    const n = (x) => (x || []).length;
    stats += ` · 无可自动推进（提案 ${n(b.waiting_approval)}, 待修 ${n(b.waiting_review)}, 外部 ${n(b.waiting_external)}, 待办 ${n(b.waiting_todo)}, 熔断 ${n(b.circuit_broken)}, 红线 ${n(b.out_of_scope)}）`;
  } else if (dp.status) {
    const pending = [...(dp.items || []), ...(dp.deferred || [])];
    const syncItem = pending.find((it) => it && it.kind === 'sync_bindings');
    stats += ` · 可推进 (${(dp.items || []).length} 项)`;
    if (syncItem) {
      stats += ` · 待${dispatchKindLabel('sync_bindings')}`;
    }
  }
  $('top-stats').textContent = stats;
  const undoBtn = $('btn-undo');
  const redoBtn = $('btn-redo');
  const undoDepth = Number(snap.undo_depth || 0);
  const redoDepth = Number(snap.redo_depth || 0);
  if (undoBtn) {
    undoBtn.disabled = undoDepth <= 0;
    undoBtn.title = undoDepth > 0 ? `撤销上一次写操作（剩余 ${undoDepth} 步，Ctrl+Z / Cmd+Z）` : '没有可撤销的操作';
    undoBtn.setAttribute('aria-label', undoBtn.title);
  }
  if (redoBtn) {
    redoBtn.disabled = redoDepth <= 0;
    redoBtn.title = redoDepth > 0 ? `重做被撤销的操作（剩余 ${redoDepth} 步，Ctrl+Shift+Z / Cmd+Shift+Z）` : '没有可重做的操作';
    redoBtn.setAttribute('aria-label', redoBtn.title);
  }
  const extBtn = $('btn-ext-canvas');
  if (extBtn) {
    extBtn.classList.toggle('active', state.showExternalCanvas);
    extBtn.title = state.showExternalCanvas
      ? '当前画布含 external / collaborator / todo / out_of_scope；点击恢复只显示我方主干'
      : '当前只显示 mine / proposed 主干；点击显示全图';
  }
}


/* ---------------- browser host adapter ---------------- */

let hostActionSeq = 0;
let hostAppliedSeq = 0;
let hostLastVersion = '';
let hostPolling = false;

function hostDispatch(data) {
  try {
    window.dispatchEvent(new MessageEvent('message', { data }));
  } catch {
    const ev = document.createEvent('MessageEvent');
    ev.initMessageEvent('message', false, false, data, '*', '', window, null);
    window.dispatchEvent(ev);
  }
}

async function hostReadJSON(res) {
  const text = await res.text();
  if (!text) {
    return {};
  }
  try {
    return JSON.parse(text);
  } catch {
    return { ok: false, error: text };
  }
}

function hostDescribeError(data, fallback) {
  const parts = [];
  const msg = data && (data.error || data.message) ? String(data.error || data.message) : '';
  if (msg) {
    parts.push(msg);
  }
  if (data && data.detail && !parts.includes(String(data.detail))) {
    parts.push(String(data.detail));
  }
  const violations = data && data.data && Array.isArray(data.data.violations)
    ? data.data.violations
    : (data && Array.isArray(data.violations) ? data.violations : []);
  for (const v of violations) {
    if (!v) {
      continue;
    }
    let line = `G${v.gate || '?'} ${v.code || ''}: ${v.message || ''}`;
    if (v.correction) {
      line += `\n  -> ${v.correction}`;
    }
    parts.push(line);
  }
  return parts.length ? parts.join('\n') : (fallback || '请求失败');
}

function hostApplySnapshot(seq, data) {
  if (seq < hostAppliedSeq) {
    return;
  }
  hostAppliedSeq = seq;
  if (data && data.version) {
    hostLastVersion = String(data.version);
  }
  hostDispatch({ type: 'snapshot', data });
}

async function hostFetchSnapshot() {
  const seq = ++hostActionSeq;
  try {
    const res = await fetch('./api/snapshot', { cache: 'no-store', credentials: 'same-origin' });
    const data = await hostReadJSON(res);
    if (!res.ok || data.ok === false) {
      hostDispatch({ type: 'error', message: hostDescribeError(data, '读取快照失败') });
      return;
    }
    hostApplySnapshot(seq, data);
  } catch (e) {
    hostDispatch({ type: 'error', message: '读取快照失败: ' + (e && e.message ? e.message : e) });
  }
}

async function hostPostAction(msg) {
  const seq = ++hostActionSeq;
  try {
    const res = await fetch('./api/action', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
      body: JSON.stringify(msg),
    });
    const data = await hostReadJSON(res);
    if (!res.ok || data.ok === false) {
      hostDispatch({ type: 'error', message: hostDescribeError(data, '操作失败') });
      return;
    }
    if (data.source_id) {
      hostDispatch({ type: 'source.added', id: String(data.source_id) });
    }
    if (data.toast) {
      hostDispatch({ type: 'toast', level: 'info', message: String(data.toast) });
    }
    if (data.snapshot) {
      hostApplySnapshot(seq, data.snapshot);
    } else {
      await hostFetchSnapshot();
    }
  } catch (e) {
    hostDispatch({ type: 'error', message: '操作失败: ' + (e && e.message ? e.message : e) });
  }
}

async function hostCopyText(text) {
  const s = String(text == null ? '' : text);
  if (!s) {
    return false;
  }
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(s);
      return true;
    }
  } catch {
    // fall through to legacy copy
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = s;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return !!ok;
  } catch {
    return false;
  }
}

function hostOpenExternal(url) {
  const u = String(url || '').trim();
  if (!/^https?:\/\//i.test(u)) {
    hostDispatch({ type: 'error', message: '只允许打开 http(s) 外链：' + u });
    return;
  }
  window.open(u, '_blank', 'noopener');
}

function hostJoinPath(base, rel) {
  const b = String(base || '').replace(/\\/g, '/');
  const r = String(rel || '').replace(/\\/g, '/');
  if (!r) {
    return b;
  }
  if (r.startsWith('/')) {
    return r;
  }
  const parts = (b ? b.split('/') : []).filter((x) => x !== '');
  for (const seg of r.split('/')) {
    if (!seg || seg === '.') {
      continue;
    }
    if (seg === '..') {
      if (parts.length) {
        parts.pop();
      }
      continue;
    }
    parts.push(seg);
  }
  return '/' + parts.join('/');
}

function hostIdeScheme() {
  let ide = '';
  try {
    ide = new URLSearchParams(window.location.search).get('ide') || '';
  } catch {
    ide = '';
  }
  if (!ide) {
    try {
      ide = window.localStorage
        ? (window.localStorage.getItem('reqboard.ide') || window.localStorage.getItem('ide') || '')
        : '';
    } catch {
      ide = '';
    }
  }
  ide = String(ide || 'vscode').trim().toLowerCase();
  if (ide === 'vscode' || ide === 'cursor') {
    return ide;
  }
  return 'vscode';
}

function hostRepoPath(repoName) {
  const snap = state.snap || {};
  const root = String(snap.root || '');
  const repos = (snap.config && Array.isArray(snap.config.repos)) ? snap.config.repos : [];
  const repo = repos.find((r) => r && r.name === repoName);
  const base = repo ? String(repo.path || '') : '';
  if (!base) {
    return root;
  }
  if (base.startsWith('/')) {
    return base;
  }
  return hostJoinPath(root, base);
}

function hostSshHost() {
  if (hostEmbedSshHost !== null) {
    return hostEmbedSshHost;
  }
  const params = new URLSearchParams(window.location.search);
  const queryHost = params.get('sshHost') ?? params.get('ssh_host');
  if (queryHost !== null) {
    return hostNormalizeSshHost(queryHost);
  }
  return hostNormalizeSshHost(state.snap && state.snap.ui_ssh_host);
}

function hostOpenDiffInIDE(msg) {
  const repoName = String((msg && msg.repo) || '');
  const file = String((msg && msg.file) || '');
  if (!file) {
    return;
  }
  const rawLine = Number((msg && msg.line) || 0);
  const line = rawLine > 0 ? rawLine : 1;
  const repoPath = hostRepoPath(repoName);
  let abs = file.startsWith('/') ? file : hostJoinPath(repoPath, file);
  if (!abs.startsWith('/')) {
    abs = '/' + abs;
  }
  const ide = hostIdeScheme();
  const sshHost = hostSshHost();
  const encodedPath = encodeURI(abs).replace(/[?#]/g, encodeURIComponent);
  let target;
  if (sshHost) {
    // Remote-SSH: vscode://vscode-remote/ssh-remote+<host>/<absPath>:<line>
    target = `${ide}://vscode-remote/ssh-remote+${encodeURIComponent(sshHost)}${encodedPath}:${line}`;
  } else {
    // Native local IDE file links: vscode://file/<absPath>:<line>, cursor://file/...
    target = `${ide}://file${encodedPath}:${line}`;
  }
  try {
    window.open(target, '_blank', 'noopener');
  } catch {
    // custom protocol handlers are best-effort
  }
  hostCopyText(abs + ':' + line).then((copied) => {
    const suffix = copied ? '（已复制路径）' : '';
    if (sshHost) {
      showToast(`已通过 Remote-SSH (${sshHost}) 打开：${abs}:${line}${suffix}`, 'info');
    } else {
      showToast(`路径已就绪：${abs}:${line}${suffix}`, 'info');
    }
  });
}

function hostPickSource() {
  const layer = $('popup-layer');
  if (!layer) {
    return;
  }
  const old = document.querySelector('.source-pick-popup');
  if (old) {
    old.remove();
  }
  const div = document.createElement('div');
  div.className = 'popup source-pick-popup';
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>导入本地文档 / URL</h4>
    <label>本地路径或 http(s) URL</label>
    <input id="host-source-pick-path" placeholder="docs/meeting.md 或 https://example.com/doc">
    <label>标题（可选，默认取文件名）</label>
    <input id="host-source-pick-title" placeholder="评审会议补充口径">
    <div class="row"><button data-cancel>取消</button><button class="primary" data-confirm>导入</button></div>`;
  layer.appendChild(div);
  positionPopup(div, window.innerWidth / 2 - 170, 140);
  const close = () => div.remove();
  div.querySelector('[data-close]').onclick = close;
  div.querySelector('[data-cancel]').onclick = close;
  const input = div.querySelector('#host-source-pick-path');
  const titleInput = div.querySelector('#host-source-pick-title');
  const submit = () => {
    const raw = input ? input.value.trim() : '';
    if (!raw) {
      showToast('请输入本地文档路径或 http(s) URL', 'error');
      if (input) {
        input.focus();
      }
      return;
    }
    const title = titleInput ? titleInput.value.trim() : '';
    const isURL = /^https?:\/\//i.test(raw);
    const msg = { type: 'source.add', kind: 'doc' };
    if (title) {
      msg.title = title;
    } else {
      const base = raw.split(/[\\/]/).pop().split(/[?#]/)[0].replace(/\.(md|markdown|txt)$/i, '');
      msg.title = base || (isURL ? 'url-source' : 'source');
    }
    if (isURL) {
      msg.url = raw;
    } else {
      msg.path = raw;
    }
    close();
    hostPostAction(msg);
    showToast('正在导入补充来源…', 'info');
  };
  div.querySelector('[data-confirm]').onclick = submit;
  for (const el of [input, titleInput]) {
    if (!el) {
      continue;
    }
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        submit();
      } else if (e.key === 'Escape') {
        e.preventDefault();
        close();
      }
    });
  }
  if (input) {
    input.focus();
  }
}

async function hostPollVersion() {
  if (hostPolling) {
    return;
  }
  if (document.visibilityState === 'hidden') {
    return;
  }
  if (isTypingTarget(document.activeElement) || state.popup || state.drag || state.pan || state.connect) {
    return;
  }
  hostPolling = true;
  try {
    const res = await fetch('./api/version', { cache: 'no-store', credentials: 'same-origin' });
    if (!res.ok) {
      return;
    }
    const data = await hostReadJSON(res);
    const ver = data && data.version ? String(data.version) : '';
    if (!ver) {
      return;
    }
    if (!hostLastVersion || ver !== hostLastVersion) {
      await hostFetchSnapshot();
    }
  } catch {
    // polling is best-effort
  } finally {
    hostPolling = false;
  }
}

function handleHostMessage(msg) {
  if (!msg || typeof msg !== 'object') {
    return;
  }
  switch (msg.type) {
    case 'ready':
    case 'refresh':
      hostFetchSnapshot();
      return;
    case 'open.diff':
      if (typeof openGitDiffPopup === 'function') {
        openGitDiffPopup(msg);
        return;
      }
      hostOpenDiffInIDE(msg);
      return;
    case 'source.pick':
      hostPickSource();
      return;
    case 'clipboard.write':
      hostCopyText(msg.text).then(() => {
        if (msg.text) {
          hostDispatch({ type: 'toast', level: 'info', message: String(msg.toast || '已复制') });
        }
      });
      return;
    case 'open.external':
      hostOpenExternal(msg.url);
      return;
    case 'open.session': {
      const sid = String(msg.sessionId || '');
      if (!sid) {
        hostDispatch({ type: 'toast', level: 'info', message: '当前没有 Orchestrator session_id；先运行 reqboard dispatch。' });
        return;
      }
      hostCopyText(sid).then((copied) => {
        hostDispatch({ type: 'toast', level: 'info', message: `会话 ID 已就绪${copied ? '（已复制）' : ''}：${sid}` });
      });
      return;
    }
    case 'copy.goal': {
      const goal = state.snap && state.snap.requirement_name ? String(state.snap.requirement_name) : '';
      hostCopyText(goal).then(() => {
        hostDispatch({ type: 'toast', level: 'info', message: goal ? `已复制需求名：${goal}` : '已复制' });
      });
      return;
    }
    case 'agent.launch':
    case 'launcher.openSettings':
      hostDispatch({ type: 'toast', level: 'info', message: 'Web UI 不依赖 IDE 终端；请复制节点/PRD 指令后在本机终端执行。' });
      return;
    default:
      hostPostAction(msg);
      return;
  }
}

window.setInterval(hostPollVersion, 3000);
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') {
    hostPollVersion();
  }
});
