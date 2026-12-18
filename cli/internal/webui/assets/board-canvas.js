// ReqBoard UI Module 3/6: DAG SVG/node canvas, viewport pan/zoom, hover peek
'use strict';

/* ---------------- DAG ---------------- */

function renderSVG() {
  const edges = allEdges();
  const nodes = visibleNodes();
  const pos = {};
  for (const n of nodes) {
    pos[n.id] = n.position || { x: 0, y: 0 };
  }
  const parts = [];
  for (const e of edges) {
    const from = pos[e.from];
    const to = pos[e.to];
    if (!from || !to) {
      continue;
    }
    const x1 = from.x + NODE_W;
    const y1 = from.y + NODE_H / 2;
    const x2 = to.x;
    const y2 = to.y + NODE_H / 2;
    const dx = Math.max(40, Math.abs(x2 - x1) / 2);
    const d = `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
    parts.push(`<path class="edge ${esc(e.kind)}" data-from="${esc(e.from)}" data-to="${esc(e.to)}" d="${d}"><title>${esc(`${e.from} → ${e.to} [${e.kind}] ${e.note || ''}`)}</title></path>`);
    parts.push(`<path class="edge-hit" d="${d}" data-edge="${esc(e.id)}"><title>${esc(`${e.from} → ${e.to} [${e.kind}] ${e.note || ''}`)}</title></path>`);
    if (e.kind === 'mocked') {
      const mx = (x1 + x2) / 2;
      const my = (y1 + y2) / 2;
      parts.push(`<g class="mock-pill" data-from="${esc(e.from)}" data-to="${esc(e.to)}"><rect x="${mx - 22}" y="${my - 9}" width="44" height="18" rx="9"></rect><text x="${mx}" y="${my + 4}" text-anchor="middle">mock</text></g>`);
    }
  }
  if (state.connect) {
    const c = state.connect;
    const dx = Math.max(30, Math.abs(c.x2 - c.x1) / 2);
    const d = `M ${c.x1} ${c.y1} C ${c.x1 + dx} ${c.y1}, ${c.x2 - dx} ${c.y2}, ${c.x2} ${c.y2}`;
    parts.push(`<path class="edge hard" style="stroke-dasharray:5 4" d="${d}"></path>`);
  }
  $('dag-edges').innerHTML = parts.join('');
}

function prerequisiteLabel(n, fallback) {
  if (!n) {
    return shortLabel(fallback);
  }
  return isTodoNode(n) ? todoKindLabel(n) : shortLabel(n.title);
}

function extPillHTML(e) {
  const from = findNode(e.from);
  const done = !!from && from.status === 'done';
  const todo = isTodoNode(from);
  let cls = 'hard';
  let prefix = '等:';
  if (done) {
    cls = 'ready';
    prefix = '✓';
  } else if (e.kind === 'mocked') {
    cls = 'mocked';
    prefix = 'mock:';
  } else if (e.kind === 'stale') {
    cls = 'stale';
    prefix = '待:';
  }
  if (todo) {
    cls += ' todo';
  }
  const tip = `${from ? from.title : e.from} · ${done ? '已就绪' : e.kind}${e.note ? ' · ' + e.note : ''}`;
  return `<button class="ext-pill ${cls}" data-ext-edge="${esc(e.id)}" title="${esc(tip)}">${prefix}${esc(prerequisiteLabel(from, e.from))}</button>`;
}

function nodeHTML(n) {
  const st = (state.snap.check && state.snap.check.node_stats && state.snap.check.node_stats[n.id]) || {};
  const edges = allEdges();
  const bindings = state.snap.bindings || [];
  const mockDebt = (n.self_mocks || []).filter((m) => !m.resolved).length +
    edges.filter((e) => e.to === n.id && e.kind === 'mocked').length +
    bindings.filter((b) => b.node_id === n.id && b.role === 'mock').length;
  const cls = ['dag-node', 'status-' + n.status];
  if (n.status === 'proposed') { cls.push('proposed'); }
  if (n.status === 'deprecated') { cls.push('deprecated'); }
  if (n.stale) { cls.push('stale'); }
  if (n.hold) { cls.push('hold'); }
  if (n.id === state.selectedNode) { cls.push('selected'); }
  const p = n.position || { x: 0, y: 0 };
  const badges = [];
  badges.push(`<span class="chip scope-${esc(n.scope)}">${esc(scopeLabel(n.scope))}</span>`);
  badges.push(`<span class="chip ${n.status === 'done' ? 'done' : ''}">${esc(statusLabel(n.status))}</span>`);
  if (n.stale) {
    badges.push(`<span class="chip stale" title="${esc(n.stale_reason || 'PRD 或上游变更，待复核')}">待复核</span>`);
  }
  if (mockDebt > 0) { badges.push(`<span class="chip mock" title="Mock 债">mock ${mockDebt}</span>`); }
  if (n.hold) { badges.push('<span class="chip hold" title="已暂停自动推进（hold），调度器不会派发；点击节点可在右侧一键恢复">已暂停</span>'); }
  const sourceAnchors = (n.prd_refs || []).filter(isSourceAnchor);
  const refTotal = ((n.refs || []).length) + sourceAnchors.length;
  if (refTotal > 0) {
    badges.push(`<span class="chip ref" title="外部依据 ${(n.refs || []).length} 条 · 补充来源锚点 ${sourceAnchors.length} 个">依据 ${refTotal}</span>`);
  }
  const extEdges = isMainNode(n) ? prerequisiteInEdges(n.id) : [];
  const extPills = extEdges.length
    ? `<div class="node-ext-pills">${extEdges.map(extPillHTML).join('')}</div>`
    : '';
  const sourceChips = sourceAnchors.length
    ? `<div class="node-source-anchors">${sourceAnchors.slice(0, 3).map((r) => `<button class="node-anchor-chip" data-anchor-chip="${esc(r)}" title="定位补充来源段落：@${esc(r)}">@${esc(r)}</button>`).join('')}${sourceAnchors.length > 3 ? `<button class="node-anchor-more" data-anchor-more="${esc(n.id)}" title="查看全部 ${sourceAnchors.length} 个补充来源锚点">+${sourceAnchors.length - 3}</button>` : ''}</div>`
    : '';
  const session = n.session_id
    ? `<a class="node-session" data-session="${esc(n.session_id)}" title="打开 Orchestrator session">会话</a>`
    : '';
  const proposed = n.status === 'proposed'
    ? `<div class="node-proposed-actions"><button data-approve="${esc(n.id)}">批准</button><button data-reject="${esc(n.id)}">驳回</button></div>`
    : '';
  return `<div class="${cls.join(' ')}" data-node="${esc(n.id)}" style="left:${p.x}px;top:${p.y}px">
    <div class="node-title" title="${esc(n.title)}">${esc(n.title)}</div>
    <div class="node-badges">${badges.join('')}</div>
    ${extPills}
    ${sourceChips}
    <div class="node-meta">
      <span><span class="diffstat"><span class="add">+${st.added || 0}</span> <span class="del">-${st.deleted || 0}</span></span> ${session}</span>
    </div>
    ${proposed}
    <div class="node-port" data-port="${esc(n.id)}" title="拖拽到目标节点建边"></div>
  </div>`;
}

function applyTransform(animate) {
  const world = $('dag-world');
  world.classList.toggle('camera-anim', !!animate);
  world.style.transform = `translate(${state.view.tx}px, ${state.view.ty}px) scale(${state.view.scale})`;
}

function fitView() {
  const nodes = visibleNodes();
  if (!nodes.length) {
    state.view = { scale: 1, tx: 40, ty: 40, initialized: true };
    applyTransform();
    return;
  }
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (const n of nodes) {
    const p = n.position || { x: 0, y: 0 };
    minX = Math.min(minX, p.x);
    minY = Math.min(minY, p.y);
    maxX = Math.max(maxX, p.x + NODE_W);
    maxY = Math.max(maxY, p.y + NODE_H);
  }
  const vp = $('dag-viewport');
  const vw = vp.clientWidth || 600;
  const vh = vp.clientHeight || 500;
  const w = Math.max(200, maxX - minX);
  const h = Math.max(120, maxY - minY);
  const scale = Math.max(0.08, Math.min(1.15, Math.min((vw - 80) / w, (vh - 80) / h)));
  state.view.scale = scale;
  state.view.tx = (vw - w * scale) / 2 - minX * scale;
  state.view.ty = (vh - h * scale) / 2 - minY * scale;
  state.view.initialized = true;
  applyTransform();
}

function renderDAG() {
  const nodes = visibleNodes();
  $('dag-nodes').innerHTML = nodes.map(nodeHTML).join('') ||
    '<div class="empty" style="position:absolute;left:20px;top:20px">DAG 为空；双击画布或点 + 节点新建。</div>';
  renderSVG();
  if (!state.view.initialized) {
    fitView();
  } else {
    applyTransform();
  }
  applyExternalHighlight();
}

function selectNode(id, opts) {
  const n = findNode(id);
  if (!n) {
    return;
  }
  const o = opts || {};
  state.selectedNode = id;
  state.selectedExternal = null;
  const anchorSet = state.anchorLinkedNodes || [];
  if (anchorSet.length && anchorSet.indexOf(id) < 0) {
    state.anchorLinkedNodes = [];
    state.anchorBarClosed = false;
  }
  if (o.syncPRD !== false && n.prd_refs && n.prd_refs.length) {
    state.selectedAnchor = n.prd_refs[0];
    ensureAnchorTab(state.selectedAnchor);
  }
  const cards = document.querySelectorAll('.dag-node');
  for (const el of cards) {
    el.classList.toggle('selected', el.dataset.node === id);
  }
  highlightPRD();
  renderRight();
  const diffBody = $('diff-body');
  if (diffBody) {
    diffBody.scrollTop = 0;
  }
  applyExternalHighlight();
  renderAnchorLinks();
  if (o.scrollPRD !== false && state.selectedAnchor) {
    const block = document.querySelector(`.prd-block[data-anchor="${selEsc(state.selectedAnchor)}"]`);
    scrollIntoViewSafe(block, { block: 'center', behavior: 'smooth' });
  }
  if (o.center) {
    centerOnNode(n);
  }
}

function pulseNode(id) {
  pulseElement(document.querySelector(`.dag-node[data-node="${selEsc(id)}"]`));
}

function nodeBox(n) {
  const p = (n && n.position) || { x: 0, y: 0 };
  const el = n ? document.querySelector(`.dag-node[data-node="${selEsc(n.id)}"]`) : null;
  const w = el && el.offsetWidth > 0 ? el.offsetWidth : NODE_W;
  const h = el && el.offsetHeight > 0 ? el.offsetHeight : NODE_H;
  return { x: p.x, y: p.y, w, h };
}

function adaptiveSingleScale(box) {
  const vp = $('dag-viewport');
  const vw = vp.clientWidth || 600;
  const vh = vp.clientHeight || 500;
  const targetW = (vw * 0.44) / Math.max(180, box.w || NODE_W);
  const targetH = (vh * 0.48) / Math.max(100, box.h || NODE_H);
  return Math.max(1.05, Math.min(1.55, Math.min(targetW, targetH)));
}

function centerOnRect(minX, minY, maxX, maxY, scale, animate) {
  const vp = $('dag-viewport');
  const vw = vp.clientWidth || 600;
  const vh = vp.clientHeight || 500;
  state.view.scale = clampScale(scale);
  state.view.tx = (vw - (maxX - minX) * state.view.scale) / 2 - minX * state.view.scale;
  state.view.ty = (vh - (maxY - minY) * state.view.scale) / 2 - minY * state.view.scale;
  state.view.initialized = true;
  applyTransform(animate !== false);
}

function centerOnNode(n, opts) {
  if (!n || !canvasNode(n.id)) {
    return false;
  }
  const o = opts || {};
  const box = nodeBox(n);
  const adaptive = adaptiveSingleScale(box);
  let scale = state.view.scale;
  if (typeof o.scale === 'number') {
    scale = o.scale;
  } else if (o.zoom !== false) {
    scale = Math.max(scale, adaptive);
  }
  centerOnRect(box.x, box.y, box.x + box.w, box.y + box.h, scale, o.animate !== false);
  if (o.pulse !== false) {
    pulseNode(n.id);
  }
  return true;
}

function focusCanvasNodes(nodes, opts) {
  const o = opts || {};
  const list = (nodes || []).filter((n) => n && canvasNode(n.id));
  if (!list.length) {
    return false;
  }
  if (list.length === 1) {
    const box = nodeBox(list[0]);
    const adaptive = adaptiveSingleScale(box);
    const scale = o.exactAdaptive ? adaptive : Math.max(state.view.scale, adaptive);
    centerOnNode(list[0], { scale: Math.min(1.8, scale), pulse: o.pulse, animate: o.animate });
    return true;
  }
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (const n of list) {
    const box = nodeBox(n);
    minX = Math.min(minX, box.x);
    minY = Math.min(minY, box.y);
    maxX = Math.max(maxX, box.x + box.w);
    maxY = Math.max(maxY, box.y + box.h);
  }
  const vp = $('dag-viewport');
  const vw = vp.clientWidth || 600;
  const vh = vp.clientHeight || 500;
  const w = Math.max(1, maxX - minX);
  const h = Math.max(1, maxY - minY);
  const fit = Math.min((vw - 96) / w, (vh - 96) / h);
  if (fit < 0.78) {
    const box = nodeBox(list[0]);
    centerOnNode(list[0], { scale: adaptiveSingleScale(box), pulse: o.pulse, animate: o.animate });
    if (o.pulse !== false) {
      for (let i = 1; i < list.length; i++) {
        pulseNode(list[i].id);
      }
    }
    return true;
  }
  centerOnRect(minX, minY, maxX, maxY, Math.max(0.78, Math.min(1.35, fit)), o.animate !== false);
  if (o.pulse !== false) {
    for (const n of list) {
      pulseNode(n.id);
    }
  }
  return true;
}

function commitHoverPeek() {
  const hp = state.hoverPeek;
  if (hp.enterTimer) {
    clearTimeout(hp.enterTimer);
    hp.enterTimer = null;
  }
  if (hp.leaveTimer) {
    clearTimeout(hp.leaveTimer);
    hp.leaveTimer = null;
  }
  hp.savedView = null;
  hp.activeKind = null;
  hp.activeId = null;
  if (state.hoverAnchorLinkedNodes.length) {
    state.hoverAnchorLinkedNodes = [];
  }
}

function beginHoverPeek(kind, id, focusFn, delayMs) {
  const hp = state.hoverPeek;
  if (hp.leaveTimer) {
    clearTimeout(hp.leaveTimer);
    hp.leaveTimer = null;
  }
  if (hp.enterTimer) {
    clearTimeout(hp.enterTimer);
    hp.enterTimer = null;
  }
  if (hp.activeKind === kind && hp.activeId === id) {
    return;
  }
  if (!hp.savedView && state.view.initialized) {
    hp.savedView = { scale: state.view.scale, tx: state.view.tx, ty: state.view.ty };
  }
  const run = () => {
    hp.enterTimer = null;
    const moved = focusFn();
    if (moved) {
      hp.activeKind = kind;
      hp.activeId = id;
    } else if (!hp.activeKind) {
      hp.savedView = null;
    }
  };
  const wait = hp.activeKind ? 0 : (typeof delayMs === 'number' ? delayMs : 100);
  if (wait <= 0) {
    run();
  } else {
    hp.enterTimer = setTimeout(run, wait);
  }
}

function scheduleEndHoverPeek(kind, id, onRestore) {
  const hp = state.hoverPeek;
  if (hp.enterTimer) {
    clearTimeout(hp.enterTimer);
    hp.enterTimer = null;
  }
  if (hp.leaveTimer) {
    clearTimeout(hp.leaveTimer);
  }
  hp.leaveTimer = setTimeout(() => {
    hp.leaveTimer = null;
    if (typeof onRestore === 'function') {
      onRestore();
    }
    if (hp.activeKind && (hp.activeKind !== kind || hp.activeId !== id)) {
      return;
    }
    const saved = hp.savedView;
    hp.savedView = null;
    hp.activeKind = null;
    hp.activeId = null;
    if (saved) {
      state.view.scale = saved.scale;
      state.view.tx = saved.tx;
      state.view.ty = saved.ty;
      state.view.initialized = true;
      applyTransform(true);
    }
  }, 120);
}

function clearSelection() {
  state.selectedNode = null;
  state.selectedAnchor = null;
  state.selectedExternal = null;
  state.hoverExternal = null;
  state.anchorLinkedNodes = [];
  state.anchorBarClosed = false;
  for (const el of document.querySelectorAll('.dag-node')) {
    el.classList.remove('selected', 'anchor-linked', 'ext-linked', 'neighbor-linked', 'dimmed');
  }
  highlightPRD();
  applyExternalHighlight();
  renderAnchorLinks();
  renderRight();
}

function worldPoint(clientX, clientY) {
  const rect = $('dag-viewport').getBoundingClientRect();
  return {
    x: (clientX - rect.left - state.view.tx) / state.view.scale,
    y: (clientY - rect.top - state.view.ty) / state.view.scale,
  };
}

function viewportCenterWorld() {
  const vp = $('dag-viewport');
  const rect = vp.getBoundingClientRect();
  return worldPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
}

function createNodeAt(x, y, title, refs) {
  const temp = {
    id: 'tmp-' + Date.now(),
    title,
    scope: 'mine',
    status: 'pending',
    stale: false,
    prd_refs: refs || [],
    self_mocks: [],
    review_notes: [],
    hold: false,
    position: { x, y },
  };
  state.snap.dag.nodes.push(temp);
  renderDAG();
  renderTop();
  post({ type: 'node.create', title, prdRefs: refs || [], x, y });
  showToast('节点已创建（直写 dag.json）', 'info');
}

