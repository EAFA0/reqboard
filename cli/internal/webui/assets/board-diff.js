// ReqBoard UI Module: read-only git diff popup (zero LSP, zero code editing)
'use strict';

const gdiffState = {
  el: null,
  data: null,
  params: null,
  view: 'unified',
  seq: 0,
  queue: [],
  queueIndex: -1,
  onKey: null,
};

function gdiffClose() {
  gdiffState.seq++;
  if (gdiffState.el) {
    gdiffState.el.remove();
    gdiffState.el = null;
  }
  if (gdiffState.onKey) {
    document.removeEventListener('keydown', gdiffState.onKey, true);
    gdiffState.onKey = null;
  }
  gdiffState.data = null;
  gdiffState.params = null;
}

function gdiffEnsureModal() {
  if (gdiffState.el) {
    return gdiffState.el;
  }
  const overlay = document.createElement('div');
  overlay.className = 'gdiff-overlay';
  overlay.innerHTML = `<div class="gdiff-modal" role="dialog" aria-modal="true" aria-label="只读 Git Diff">
    <div class="gdiff-head">
      <div class="gdiff-title"><span class="gdiff-repo"></span><span class="gdiff-colon"> : </span><span class="gdiff-file"></span></div>
      <div class="gdiff-meta"></div>
      <div class="gdiff-actions">
        <div class="gdiff-view-toggle" role="group" aria-label="视图切换">
          <button type="button" data-gdiff-view="unified" title="统一视图">Unified</button>
          <button type="button" data-gdiff-view="split" title="双栏对比">Split</button>
        </div>
        <button type="button" class="gdiff-btn" data-gdiff-copy title="复制文件路径">复制路径</button>
        <button type="button" class="gdiff-btn primary" data-gdiff-ide title="在 IDE 中打开当前文件与目标行">↗ 在 IDE 中打开</button>
        <button type="button" class="gdiff-close" data-gdiff-close aria-label="关闭" title="关闭 (Esc)">×</button>
      </div>
    </div>
    <div class="gdiff-body"></div>
  </div>`;
  overlay.addEventListener('click', (e) => {
    if (e.target === overlay || e.target.closest('[data-gdiff-close]')) {
      gdiffClose();
      return;
    }
    const viewBtn = e.target.closest('[data-gdiff-view]');
    if (viewBtn) {
      gdiffState.view = viewBtn.dataset.gdiffView === 'split' ? 'split' : 'unified';
      gdiffRender();
      return;
    }
    if (e.target.closest('[data-gdiff-copy]')) {
      const d = gdiffState.data || {};
      const p = gdiffState.params || {};
      const path = String(d.abs_path || p.file || '');
      hostCopyText(path).then((copied) => {
        showToast(copied ? '已复制路径：' + path : '复制失败，请手动复制：' + path, copied ? 'info' : 'error');
      });
      return;
    }
    const ideBtn = e.target.closest('[data-gdiff-ide]');
    if (ideBtn) {
      gdiffOpenIDE(Number(ideBtn.dataset.gdiffLine || 0));
      return;
    }
    const lnBtn = e.target.closest('[data-gdiff-line]');
    if (lnBtn) {
      gdiffOpenIDE(Number(lnBtn.dataset.gdiffLine || 0));
      return;
    }
    const hunkHead = e.target.closest('[data-gdiff-hunk]');
    if (hunkHead) {
      const body = overlay.querySelector(`[data-gdiff-hunk-body="${hunkHead.dataset.gdiffHunk}"]`);
      if (body) {
        const collapsed = body.classList.toggle('collapsed');
        hunkHead.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
      }
      return;
    }
    const nav = e.target.closest('[data-gdiff-nav]');
    if (nav) {
      gdiffNavigate(Number(nav.dataset.gdiffNav || 0));
    }
  });
  document.body.appendChild(overlay);
  gdiffState.el = overlay;
  gdiffState.onKey = (e) => {
    if (e.key === 'Escape' && gdiffState.el) {
      e.preventDefault();
      e.stopImmediatePropagation();
      gdiffClose();
    }
  };
  document.addEventListener('keydown', gdiffState.onKey, true);
  return overlay;
}

function gdiffTargetLine() {
  const d = gdiffState.data || {};
  const p = gdiffState.params || {};
  const focus = Number(d.focus_line || 0);
  if (focus > 0) {
    return focus;
  }
  const line = Number(p.line || 0);
  return line > 0 ? line : 0;
}

function gdiffOpenIDE(line) {
  const p = gdiffState.params || {};
  if (!p.repo || !p.file) {
    return;
  }
  const target = Number(line || 0) > 0 ? Number(line) : (gdiffTargetLine() || 1);
  hostOpenDiffInIDE({ repo: p.repo, file: p.file, line: target });
}

function gdiffNavigate(delta) {
  if (!gdiffState.queue.length || gdiffState.queueIndex < 0) {
    return;
  }
  const next = gdiffState.queueIndex + delta;
  if (next < 0 || next >= gdiffState.queue.length) {
    return;
  }
  const item = gdiffState.queue[next] || {};
  openGitDiffPopup({
    type: 'open.diff',
    repo: item.repo,
    file: item.file,
    symbol: item.symbol,
    line: Number(item.line || 0),
    symbolQueue: gdiffState.queue,
    queueIndex: next,
  });
}

function gdiffSplitRows(lines) {
  const rows = [];
  const dels = [];
  const flushDels = () => {
    while (dels.length) {
      rows.push({ left: dels.shift(), right: null });
    }
  };
  for (const l of lines || []) {
    const kind = l.kind === 'add' ? 'add' : (l.kind === 'del' ? 'del' : 'ctx');
    if (kind === 'del') {
      dels.push(l);
    } else if (kind === 'add') {
      rows.push({ left: dels.length ? dels.shift() : null, right: l });
    } else {
      flushDels();
      rows.push({ left: l, right: l, ctx: true });
    }
  }
  flushDels();
  return rows;
}

function gdiffLineNum(line, side, kind) {
  const n = Number(line || 0);
  if (side === 'new' && kind !== 'del' && n > 0) {
    return `<button type="button" class="gdiff-ln new clickable" data-gdiff-line="${n}" title="在 IDE 打开第 ${n} 行">${n}</button>`;
  }
  return `<span class="gdiff-ln ${side}">${n > 0 && !(side === 'new' && kind === 'del') ? n : ''}</span>`;
}

function gdiffHunkHTML(hi, header, inner) {
  return `<div class="gdiff-hunk">
    <button type="button" class="gdiff-hunk-head" data-gdiff-hunk="${hi}" aria-expanded="true">${esc(header || '')}</button>
    <div class="gdiff-hunk-body" data-gdiff-hunk-body="${hi}">${inner}</div>
  </div>`;
}

function gdiffRenderUnified(hunks, target) {
  return (hunks || []).map((h, hi) => {
    const inner = (h.lines || []).map((l) => {
      const kind = l.kind === 'add' ? 'add' : (l.kind === 'del' ? 'del' : 'ctx');
      const sign = kind === 'add' ? '+' : (kind === 'del' ? '-' : ' ');
      const hit = kind !== 'del' && target > 0 && Number(l.new_line) === target;
      return `<div class="gdiff-line ${kind}${hit ? ' target' : ''}">
        ${gdiffLineNum(l.old_line, 'old', kind)}${gdiffLineNum(l.new_line, 'new', kind)}
        <span class="gdiff-sign">${sign}</span><span class="gdiff-text">${esc(l.text || '')}</span>
      </div>`;
    }).join('');
    return gdiffHunkHTML(hi, h.header, inner || '<div class="gdiff-empty small">（空 Hunk）</div>');
  }).join('');
}

function gdiffRenderSplit(hunks, target) {
  return (hunks || []).map((h, hi) => {
    const inner = gdiffSplitRows(h.lines).map((row) => {
      const left = row.left;
      const right = row.right;
      const hit = !!(right && right.kind !== 'del' && target > 0 && Number(right.new_line) === target);
      const leftHTML = left
        ? `${gdiffLineNum(left.old_line, 'old', left.kind || 'ctx')}<span class="gdiff-text ${row.ctx ? 'ctx' : 'del'}">${esc(left.text || '')}</span>`
        : '<span class="gdiff-ln old"></span><span class="gdiff-text empty-cell"></span>';
      const rightKind = right ? (right.kind === 'add' ? 'add' : 'ctx') : 'ctx';
      const rightHTML = right
        ? `${gdiffLineNum(right.new_line, 'new', right.kind || 'ctx')}<span class="gdiff-text ${rightKind}">${esc(right.text || '')}</span>`
        : '<span class="gdiff-ln new"></span><span class="gdiff-text empty-cell"></span>';
      return `<div class="gdiff-srow${hit ? ' target' : ''}">${leftHTML}${rightHTML}</div>`;
    }).join('');
    return gdiffHunkHTML(hi, h.header, inner || '<div class="gdiff-empty small">（空 Hunk）</div>');
  }).join('');
}

function gdiffRender() {
  const overlay = gdiffState.el;
  if (!overlay) {
    return;
  }
  const p = gdiffState.params || {};
  const d = gdiffState.data;
  overlay.querySelector('.gdiff-repo').textContent = p.repo || '';
  overlay.querySelector('.gdiff-file').textContent = p.file || '';
  const meta = overlay.querySelector('.gdiff-meta');
  const body = overlay.querySelector('.gdiff-body');
  const ok = !!(d && d.ok !== false);
  const hunks = ok && Array.isArray(d.hunks) ? d.hunks : [];
  const target = gdiffTargetLine();
  const stats = ok
    ? `<span class="gdiff-stat"><span class="add">+${Number(d.added || 0)}</span> / <span class="del">-${Number(d.deleted || 0)}</span></span>`
    : '';
  const base = ok && d.base_ref
    ? `<span class="gdiff-base" title="base_ref: ${esc(d.base_ref)}">${esc(String(d.base_ref).slice(0, 10))}</span>`
    : '';
  const status = ok && d.status ? `<span class="gdiff-badge">${esc(d.status)}</span>` : '';
  const binary = ok && d.binary ? '<span class="gdiff-badge">binary</span>' : '';
  let queue = '';
  if (gdiffState.queue.length > 1 && gdiffState.queueIndex >= 0) {
    const idx = gdiffState.queueIndex;
    const total = gdiffState.queue.length;
    queue = `<span class="gdiff-queue"><button type="button" data-gdiff-nav="-1" title="上一个符号"${idx <= 0 ? ' disabled' : ''}>‹</button><span>${idx + 1}/${total}</span><button type="button" data-gdiff-nav="1" title="下一个符号"${idx >= total - 1 ? ' disabled' : ''}>›</button></span>`;
  }
  meta.innerHTML = stats + base + status + binary + queue;
  for (const btn of overlay.querySelectorAll('[data-gdiff-view]')) {
    btn.classList.toggle('active', btn.dataset.gdiffView === gdiffState.view);
  }
  const ideHint = '<button type="button" class="gdiff-btn primary" data-gdiff-ide>↗ 在 IDE 中打开</button>';
  if (!d) {
    body.innerHTML = '<div class="gdiff-empty">正在读取只读 Git Diff…</div>';
    return;
  }
  if (!ok) {
    body.innerHTML = `<div class="gdiff-empty"><div class="gdiff-empty-title">无法读取 Diff</div><div>${esc(d.error || '请求失败')}</div>${ideHint}</div>`;
    return;
  }
  if (d.binary) {
    body.innerHTML = `<div class="gdiff-empty"><div class="gdiff-empty-title">二进制文件</div><div>二进制文件仅返回二进制标记与路径，不展示文本 diff；完整内容请在 IDE 中查看。</div>${ideHint}</div>`;
    return;
  }
  if (!hunks.length) {
    body.innerHTML = `<div class="gdiff-empty"><div class="gdiff-empty-title">当前没有 Diff 改动</div><div>该文件相对 base_ref 没有 git diff hunks（可能已与基线一致、尚未改动或已被删除）；可在 IDE 中打开查看当前文件。</div>${ideHint}</div>`;
    return;
  }
  const truncated = d.truncated
    ? '<div class="gdiff-truncated">Diff 内容超过 512KB，已安全截断；完整内容请在 IDE 中打开查看。</div>'
    : '';
  const rendered = gdiffState.view === 'split'
    ? gdiffRenderSplit(hunks, target)
    : gdiffRenderUnified(hunks, target);
  body.innerHTML = truncated + `<div class="gdiff-lines">${rendered}</div>`;
  const hit = body.querySelector('.target');
  if (hit && typeof hit.scrollIntoView === 'function') {
    requestAnimationFrame(() => hit.scrollIntoView({ block: 'center', behavior: 'smooth' }));
  }
}

function openGitDiffPopup(msg) {
  const repo = String((msg && msg.repo) || '').trim();
  const file = String((msg && msg.file) || '').trim();
  const symbol = String((msg && msg.symbol) || '').trim();
  const line = Math.max(0, Number((msg && msg.line) || 0) || 0);
  if (!repo || !file) {
    showToast('缺少 repo 或 file，无法打开 Diff', 'error');
    return;
  }
  const queue = Array.isArray(msg && msg.symbolQueue) ? msg.symbolQueue : [];
  let queueIndex = -1;
  if (queue.length && msg.queueIndex !== undefined && msg.queueIndex !== null && msg.queueIndex !== '') {
    const idx = Number(msg.queueIndex);
    if (idx >= 0 && idx < queue.length) {
      queueIndex = idx;
    }
  }
  gdiffState.queue = queue;
  gdiffState.queueIndex = queueIndex;
  gdiffState.params = { repo, file, symbol, line };
  gdiffState.data = null;
  gdiffEnsureModal();
  gdiffRender();
  const seq = ++gdiffState.seq;
  const qs = new URLSearchParams({ repo, file });
  if (symbol) {
    qs.set('symbol', symbol);
  }
  if (line > 0) {
    qs.set('line', String(line));
  }
  fetch('./api/diff?' + qs.toString(), { cache: 'no-store', credentials: 'same-origin' })
    .then(async (res) => {
      const text = await res.text();
      let data = {};
      try {
        data = text ? JSON.parse(text) : {};
      } catch {
        data = { ok: false, error: text || 'invalid response' };
      }
      if (seq !== gdiffState.seq) {
        return;
      }
      gdiffState.data = (!res.ok || data.ok === false)
        ? { ok: false, error: data.error || data.detail || ('HTTP ' + res.status) }
        : data;
      gdiffRender();
    })
    .catch((e) => {
      if (seq !== gdiffState.seq) {
        return;
      }
      gdiffState.data = { ok: false, error: '读取 Diff 失败: ' + (e && e.message ? e.message : e) };
      gdiffRender();
    });
}
