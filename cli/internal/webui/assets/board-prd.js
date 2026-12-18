// ReqBoard UI Module 2/6: left PRD & supplemental source pane, anchor linking
'use strict';

/* ---------------- PRD ---------------- */

function tableHTML(text) {
  const lines = String(text || '').split('\n').map((s) => s.trim()).filter((s) => s.startsWith('|'));
  const isSep = (l) => /^\|[\s:|-]+\|$/.test(l) && l.indexOf('-') >= 0;
  const head = lines.some(isSep);
  const rows = lines.filter((l) => !isSep(l));
  return rows.map((line, i) => {
    const cells = line.replace(/^\|/, '').replace(/\|$/, '').split('|');
    const cls = 'prd-table-row' + (head && i === 0 ? ' prd-table-head' : '');
    const body = cells.map((c) => `<span class="prd-table-cell">${inlineMD(c.trim())}</span>`).join('');
    return `<div class="${cls}">${body}</div>`;
  }).join('');
}

function renderSourceTabs() {
  const el = $('source-tabs');
  if (!el) {
    return;
  }
  const tabs = [];
  tabs.push(`<button class="source-tab ${state.activeSource === 'p' ? 'active' : ''}" data-source-tab="p" title="主 PRD（强制覆盖考核）">主 PRD</button>`);
  for (const s of allSources()) {
    const refN = (s.blocks || []).filter((b) => b.kind !== 'heading' && (b.node_ids || []).length).length;
    const count = refN ? `<span class="tab-count" title="被节点引用的段数">${refN}</span>` : '';
    tabs.push(`<button class="source-tab ${state.activeSource === s.id ? 'active' : ''}" data-source-tab="${esc(s.id)}" title="${esc(s.title)}${s.url ? ' · ' + esc(s.url) : ''}">${esc(s.title)}${count}</button>`);
  }
  tabs.push('<button class="source-tab source-add" data-source-add title="添加补充来源：粘贴会议纪要/群聊拍板，或选择本地 Markdown">+ 添加来源</button>');
  el.innerHTML = tabs.join('');
}

function renderPRD() {
  const list = $('prd-list');
  if (!list) {
    return;
  }
  const tabKey = state.activeSource;
  let isMain = state.activeSource === 'p';
  let meta = isMain ? null : sourceMeta(state.activeSource);
  if (!isMain && !meta) {
    state.activeSource = 'p';
    isMain = true;
    meta = null;
  }
  state.sourceScroll[tabKey] = list.scrollTop;
  const blocks = isMain ? ((state.snap.prd && state.snap.prd.blocks) || []) : ((meta && meta.blocks) || []);
  const cov = (state.snap.prd && state.snap.prd.coverage) || {};
  const badge = $('coverage-badge');
  if (badge) {
    if (isMain) {
      const mine = Number(cov.mine_covered || 0);
      const ext = Number(cov.external_covered || 0);
      const red = Number(cov.out_of_scope || 0);
      const ign = Number(cov.ignored || 0);
      const unm = Number(cov.unmapped || 0);
      const pct = Number(cov.percent || 0).toFixed(0);
      const hasSplit = cov.mine_covered !== undefined || cov.external_covered !== undefined;
      if (unm > 0) {
        badge.textContent = `已分流 ${pct}% · 未归属 ${unm}`;
      } else {
        const segs = [];
        if (hasSplit) {
          if (mine) { segs.push(`本方 ${mine}`); }
          if (ext) { segs.push(`外部 ${ext}`); }
        } else {
          segs.push(`承接 ${Number(cov.covered || 0)}`);
        }
        if (red) { segs.push(`红线 ${red}`); }
        if (ign) { segs.push(`忽略 ${ign}`); }
        badge.textContent = segs.length ? `已分流 ${pct}%（${segs.join(' · ')}）` : `已分流 ${pct}%`;
      }
      badge.title = `主 PRD 分流构成：本方 ${mine} · 外部 ${ext} · 红线 ${red} · 忽略 ${ign} · 未归属 ${unm} / 共 ${Number(cov.total || 0)} 段（prd ignore 仅用于背景/元信息，外部耦合段落应挂前置节点）`;
    } else {
      const body = blocks.filter((b) => b.kind !== 'heading');
      const refN = body.filter((b) => (b.node_ids || []).length).length;
      badge.textContent = `引用 ${refN}/${body.length} 段`;
      badge.title = '补充来源仅标记被节点引用的段落，未引用段落保持安静灰条';
    }
  }
  const parts = [];
  if (!isMain && meta) {
    const refBlocks = blocks.filter((b) => b.kind !== 'heading' && (b.node_ids || []).length);
    const ignBlocks = blocks.filter((b) => b.coverage === 'ignored');
    const kindMap = { meeting: '会议纪要', chat: '群聊拍板', spec: '规格说明', doc: '补充文档' };
    const kindLabel = kindMap[meta.kind] || '补充来源';
    const metaSummary = [
      kindLabel,
      refBlocks.length ? `${refBlocks.length} 段被引用` : '0 引用',
      ignBlocks.length ? `${ignBlocks.length} 段已忽略` : '',
    ].filter(Boolean).join(' · ');
    const urlLink = meta.url
      ? `<a class="prd-link source-bar-link" href="${esc(meta.url)}" title="${esc(meta.url)}">原文链接</a>`
      : '';
    parts.push(`<div class="source-bar">
      <span class="source-bar-meta" title="${esc(meta.title)}">${esc(metaSummary)}</span>
      ${urlLink}
      <button class="source-remove-btn" data-source-remove="${esc(meta.id)}" data-source-title="${esc(meta.title)}" data-ref-count="${refBlocks.length}" title="从 .reqboard/sources/ 物理删除该补充来源（过时/作废来源推荐直接删除）">删除来源</button>
    </div>`);
  }
  for (const b of blocks) {
    const nodeIds = b.node_ids || [];
    let cls;
    let actions;
    if (isMain) {
      cls = ['prd-block', 'kind-' + b.kind, coverageClass(b.coverage)];
      actions = `<div class="prd-actions">
      <button data-act="create" title="新建节点并锚定此段">+ 建节点</button>
      <button data-act="ignore" title="标为背景忽略 / 恢复">${b.coverage === 'ignored' ? '恢复' : '忽略'}</button>
    </div>`;
    } else {
      const isIgnored = b.coverage === 'ignored';
      cls = ['prd-block', 'source-block', 'kind-' + b.kind, isIgnored ? 'cov-ignored' : (nodeIds.length ? 'source-referenced' : 'source-quiet')];
      actions = `<div class="prd-actions">
      <button data-act="create" title="新建节点并锚定此段">+ 建节点</button>
      <button data-act="attach" title="把该锚点追加到当前选中节点的 prd_refs">+ 挂到当前节点</button>
      <button data-act="ignore" title="标为已作废/忽略（检索与审查自动过滤）或恢复">${isIgnored ? '恢复' : '忽略'}</button>
    </div>`;
    }
    if (b.anchor === state.selectedAnchor) {
      cls.push('selected');
    }
    let inner;
    if (b.kind === 'heading') {
      const headText = stripHashes(b.text);
      const headInner = /<[a-zA-Z]/.test(headText) ? renderSafeHTML(headText) : inlineMD(headText);
      inner = `<div class="prd-heading lvl${b.level || 1}">${headInner}</div>`;
    } else if (b.kind === 'table') {
      inner = `<div class="prd-table">${tableHTML(b.text)}</div>`;
    } else if (b.kind === 'code') {
      inner = `<div class="prd-code">${esc(b.text)}</div>`;
    } else {
      inner = renderRichBlock(b.text);
    }
    const refBadge = !isMain && nodeIds.length
      ? `<span class="source-ref-badge" title="引用节点：${esc(nodeIds.join(', '))}">${nodeIds.length} 节点</span>`
      : '';
    parts.push(`<div class="${cls.join(' ')}" data-anchor="${esc(b.anchor)}" data-cov="${esc(b.coverage || '')}" data-source="${esc(isMain ? 'p' : state.activeSource)}" data-nodes="${esc(nodeIds.join(','))}">
      ${inner}${actions}${refBadge}<span class="prd-anchor">@${esc(b.anchor)}</span>
    </div>`);
  }
  const emptyText = isMain
    ? 'prd.md 为空；先运行 reqboard prd init。'
    : `补充来源「${esc(meta ? meta.title : '')}」为空；点「+ 添加来源」导入会议纪要或群聊拍板。`;
  list.innerHTML = parts.join('') || `<div class="empty">${emptyText}</div>`;
  list.scrollTop = state.sourceScroll[state.activeSource] || 0;
}

function highlightPRD() {
  const blocks = document.querySelectorAll('.prd-block');
  for (const el of blocks) {
    const nodes = (el.dataset.nodes || '').split(',').filter(Boolean);
    const on = el.dataset.anchor === state.selectedAnchor ||
      (state.selectedNode && nodes.indexOf(state.selectedNode) >= 0);
    el.classList.toggle('selected', !!on);
  }
}

function anchorLinksFor(anchor) {
  const block = document.querySelector(`.prd-block[data-anchor="${selEsc(anchor)}"]`);
  const ids = block ? (block.dataset.nodes || '').split(',').filter(Boolean) : [];
  const links = { all: ids, canvas: [], ext: [], redline: [] };
  for (const id of ids) {
    const n = findNode(id);
    if (!n) {
      continue;
    }
    if (n.scope === 'out_of_scope') {
      links.redline.push(n);
    } else if (isPrerequisiteNode(n)) {
      links.ext.push(n);
    } else if (isMainNode(n)) {
      links.canvas.push(n);
    }
  }
  return links;
}

function ensureAnchorTab(anchor) {
  const prefix = sourcePrefix(anchor);
  if (prefix === '' || prefix === 'p') {
    if (state.activeSource !== 'p') {
      state.activeSource = 'p';
      renderSourceTabs();
      renderPRD();
    }
    return;
  }
  if (sourceMeta(prefix) && state.activeSource !== prefix) {
    state.activeSource = prefix;
    renderSourceTabs();
    renderPRD();
  }
}

function selectAnchor(anchor, centerDAG) {
  if (state.prdCollapsed) {
    setPaneCollapsed('prd', false);
  }
  state.selectedAnchor = anchor;
  state.anchorBarClosed = false;
  ensureAnchorTab(anchor);
  const block = document.querySelector(`.prd-block[data-anchor="${selEsc(anchor)}"]`);
  const links = anchorLinksFor(anchor);
  state.anchorLinkedNodes = links.all.slice();
  highlightPRD();
  renderAnchorLinks();
  scrollIntoViewSafe(block, { block: 'center', behavior: 'smooth' });
  if (!links.all.length) {
    applyExternalHighlight();
    return;
  }
  if (links.canvas.length) {
    selectNode(links.canvas[0].id, { syncPRD: false, scrollPRD: false, center: false });
    if (centerDAG !== false) {
      focusCanvasNodes(links.canvas);
    }
    if (links.ext.length) {
      ensureDockShows(links.ext);
      for (const n of links.ext) {
        pulseDock(n.id);
      }
    }
    applyExternalHighlight();
    renderAnchorLinks();
    return;
  }
  if (links.ext.length) {
    focusExternalNode(links.ext[0]);
    return;
  }
  focusRedlineNode(links.redline[0]);
}

function focusAnchorNode(id) {
  const n = findNode(id);
  if (!n) {
    return;
  }
  if (n.scope === 'out_of_scope') {
    focusRedlineNode(n);
    return;
  }
  if (isPrerequisiteNode(n)) {
    focusExternalNode(n);
    return;
  }
  selectNode(n.id, { syncPRD: false, scrollPRD: false, center: false });
  focusCanvasNodes([n]);
  renderAnchorLinks();
}

function focusExternalDownstream(id, opts) {
  if (!id) {
    return false;
  }
  const downstream = downstreamOfPrerequisite(id)
    .map((e) => findNode(e.to))
    .filter((x) => x && canvasNode(x.id));
  if (downstream.length) {
    return focusCanvasNodes(downstream, opts);
  }
  if (state.showExternalCanvas) {
    const self = findNode(id);
    if (self && isCanvasNodeId(self.id)) {
      const box = nodeBox(self);
      centerOnRect(box.x, box.y, box.x + box.w, box.y + box.h, adaptiveSingleScale(box), !(opts && opts.animate === false));
      if (!(opts && opts.pulse === false)) {
        pulseNode(self.id);
      }
      return true;
    }
  }
  return false;
}

function focusExternalNode(n) {
  if (!n) {
    return;
  }
  ensureDockShows([n]);
  selectExternal(n.id, { clearNode: true });
  pulseDock(n.id);
  focusExternalDownstream(n.id);
  applyExternalHighlight();
  renderAnchorLinks();
}

function focusRedlineNode(n) {
  if (!n) {
    return;
  }
  selectNode(n.id, { syncPRD: false, scrollPRD: false, center: false });
  state.redlineOpen = true;
  renderRedline();
  applyExternalHighlight();
  const item = document.querySelector(`[data-redline-id="${selEsc(n.id)}"]`);
  if (item) {
    pulseElement(item);
    scrollIntoViewSafe(item, { block: 'center', behavior: 'smooth' });
  }
  renderAnchorLinks();
}

function ensureDockShows(nodes) {
  const list = nodes || [];
  state.dockHidden = false;
  if (typeof persistDockCollapsed === 'function') {
    persistDockCollapsed(false);
  }
  const visible = dockNodes();
  let filtered = visible;
  if (state.dockType === 'external') {
    filtered = filtered.filter((n) => !isTodoNode(n));
  } else if (state.dockType === 'todo') {
    filtered = filtered.filter(isTodoNode);
  }
  if (state.dockFilter === 'waiting') {
    filtered = filtered.filter((n) => n.status !== 'done');
  } else if (state.dockFilter === 'ready') {
    filtered = filtered.filter((n) => n.status === 'done');
  }
  const shown = new Set(filtered.map((n) => n.id));
  if (list.some((n) => !shown.has(n.id))) {
    state.dockType = 'all';
    state.dockFilter = 'all';
  }
  renderDock();
}

function pulseDock(id) {
  const card = document.querySelector(`.dock-card[data-ext-id="${selEsc(id)}"]`);
  if (!card) {
    return;
  }
  pulseElement(card);
  scrollIntoViewSafe(card, { inline: 'center', block: 'nearest', behavior: 'smooth' });
}

function anchorScopeClass(n) {
  if (!n) {
    return 'mine';
  }
  if (n.scope === 'out_of_scope') {
    return 'redline';
  }
  return isPrerequisiteNode(n) ? 'ext' : 'mine';
}

function renderAnchorLinks() {
  const el = $('anchor-links');
  if (!el) {
    return;
  }
  const nodes = (state.anchorLinkedNodes || []).map(findNode).filter(Boolean);
  if (!state.selectedAnchor || state.anchorBarClosed || !nodes.length) {
    el.classList.add('hidden');
    el.innerHTML = '';
    return;
  }
  el.classList.remove('hidden');
  const activeId = state.selectedNode || state.selectedExternal;
  const chips = nodes.map((n) => {
    const scope = anchorScopeClass(n);
    const label = scope === 'redline' ? '红线' : isTodoNode(n) ? 'TODO' : scope === 'ext' ? '外部' : '我方';
    const active = n.id === activeId ? ' active' : '';
    return `<button class="anchor-link scope-${scope}${active}" data-anchor-node="${esc(n.id)}" title="${esc(n.title)}"><span class="anchor-link-scope">${label}</span>${esc(n.title)}</button>`;
  }).join('');
  el.innerHTML = `<span class="anchor-links-title">关联节点 ${nodes.length}</span>${chips}<button class="anchor-links-close" data-anchor-links-close title="关闭关联节点条">×</button>`;
}

function createNodeFromBlock(anchor, block) {
  const text = (block.innerText || '').split('\n')[0].replace(/^[-*+]\s*/, '').trim();
  const title = text.slice(0, 60) || ('PRD ' + anchor);
  const sel = findNode(state.selectedNode);
  const base = sel && sel.position ? sel.position : { x: 100, y: 100 };
  post({
    type: 'node.create',
    title,
    prdRefs: [anchor],
    x: base.x + 300,
    y: base.y + 80,
  });
  showToast('已创建节点并锚定 ' + anchor, 'info');
}

function attachAnchorToSelected(anchor) {
  const sel = findNode(state.selectedNode);
  if (!sel) {
    showToast('先在画布选中一个节点，再挂载补充来源锚点', 'error');
    return;
  }
  const refs = (sel.prd_refs || []).slice();
  if (refs.indexOf(anchor) >= 0) {
    showToast(`节点 ${sel.id} 已挂载 @${anchor}`, 'info');
    return;
  }
  refs.push(anchor);
  post({ type: 'node.update', id: sel.id, patch: { prd_refs: refs } });
  showToast(`已把 @${anchor} 挂到 ${sel.id}`, 'info');
}

