// ReqBoard UI Module 4/6: prerequisite dock, human inbox, search, constraints
'use strict';

/* ---------------- external dock ---------------- */

function selectExternal(id, opts) {
  const o = opts || {};
  state.selectedExternal = id;
  state.hoverExternal = null;
  if (o.clearNode) {
    state.selectedNode = null;
    for (const el of document.querySelectorAll('.dag-node')) {
      el.classList.remove('selected');
    }
    renderRight();
  }
  applyExternalHighlight();
  renderDock();
  renderAnchorLinks();
}

function renderDock() {
  if (!state.snap) {
    return;
  }
  const all = dockNodes();
  const done = all.filter((n) => n.status === 'done').length;
  $('dock-count').textContent = `前置依赖 ${done}/${all.length}`;
  $('dock-count').title = `外部/协作者 ${all.filter((n) => !isTodoNode(n)).length} · TODO ${all.filter(isTodoNode).length}`;
  const dockEl = $('external-dock');
  if (dockEl) {
    dockEl.classList.toggle('collapsed', !!state.dockHidden);
  }
  const toggleBtn = $('btn-dock-toggle');
  if (toggleBtn) {
    toggleBtn.textContent = state.dockHidden ? '展开 ▾' : '收起 ▴';
    toggleBtn.title = state.dockHidden ? '展开前置依赖停靠栏' : '折叠前置依赖停靠栏';
    toggleBtn.setAttribute('aria-expanded', state.dockHidden ? 'false' : 'true');
  }
  $('dock-cards').classList.toggle('hidden', state.dockHidden);
  for (const btn of document.querySelectorAll('[data-dock-type]')) {
    btn.classList.toggle('active', btn.dataset.dockType === state.dockType);
  }
  for (const btn of document.querySelectorAll('[data-dock-filter]')) {
    btn.classList.toggle('active', btn.dataset.dockFilter === state.dockFilter);
  }
  const sel = findNode(state.selectedNode);
  const linkedToSelected = new Set();
  if (sel) {
    for (const e of prerequisiteInEdges(sel.id)) {
      linkedToSelected.add(e.from);
    }
  }
  let list = all;
  if (state.dockType === 'external') {
    list = list.filter((n) => !isTodoNode(n));
  } else if (state.dockType === 'todo') {
    list = list.filter(isTodoNode);
  }
  if (state.dockFilter === 'waiting') {
    list = list.filter((n) => n.status !== 'done');
  } else if (state.dockFilter === 'ready') {
    list = list.filter((n) => n.status === 'done');
  }
  list = list.slice().sort((a, b) => {
    const ad = a.status === 'done' ? 1 : 0;
    const bd = b.status === 'done' ? 1 : 0;
    return ad - bd;
  });
  const active = activeExternal();
  const cards = list.map((n) => {
    const downstream = downstreamOfPrerequisite(n.id);
    const mocked = downstream.filter((e) => e.kind === 'mocked').length;
    const hard = downstream.filter((e) => e.kind === 'hard').length;
    const isDone = n.status === 'done';
    const linked = linkedToSelected.has(n.id) || active === n.id;
    const todo = isTodoNode(n);
    const typeChip = todo
      ? `<span class="dock-kind kind-${esc(todoKind(n))}" title="TODO 类型">${esc(todoKindLabel(n))}</span>`
      : `<span class="dock-scope scope-${esc(n.scope)}">${esc(scopeLabel(n.scope))}</span>`;
    return `<div class="dock-card ${todo ? 'todo-card' : ''} ${isDone ? 'done' : ''} ${linked ? 'linked' : ''}" data-ext-id="${esc(n.id)}" ${todo ? 'data-todo-id="' + esc(n.id) + '"' : ''} title="${esc(n.title)}">
      <div class="dock-card-top">
        <span class="dock-card-title">${esc(n.title)}</span>
        <span class="dock-impact" title="影响我方下游节点数">→ ${downstream.length}</span>
      </div>
      <div class="dock-card-meta">
        ${typeChip}
        ${n.description ? `<span class="dock-note" title="${esc(n.description)}">${esc(n.description)}</span>` : ''}
        ${mocked ? `<span class="dock-mock" title="mocked 出边">mock ${mocked}</span>` : ''}
        ${!mocked && hard ? `<span class="dock-hard" title="hard 出边">hard ${hard}</span>` : ''}
        <button class="dock-done ${isDone ? 'checked' : ''}" data-ext-done="${esc(n.id)}" title="${isDone ? '点击切回待开发' : '标记完成'}">✓ 完成</button>
      </div>
    </div>`;
  });
  const empty = all.length === 0
    ? '没有前置依赖节点；点「+ 新增 TODO」创建 DDL / 网关 / Flag'
    : state.dockFilter === 'ready' ? '暂无已就绪前置依赖'
      : state.dockFilter === 'waiting' ? '前置依赖已全部就绪'
        : state.dockType === 'todo' ? '暂无 TODO'
          : state.dockType === 'external' ? '暂无外部/协作者依赖'
            : '没有匹配的前置依赖';
  $('dock-cards').innerHTML = cards.join('') || `<div class="empty dock-empty">${empty}</div>`;
  renderRedline();
  applyExternalHighlight();
}

function renderRedline() {
  const red = allNodes().filter((n) => n.scope === 'out_of_scope');
  const capsule = $('btn-redline');
  if (capsule) {
    capsule.textContent = `红线 (${red.length})`;
    capsule.title = `PRD 明确本期不做，禁止开发与挂载（共 ${red.length} 条）`;
  }
  const panel = $('redline-panel');
  if (!panel) {
    return;
  }
  panel.classList.toggle('hidden', !state.redlineOpen);
  if (!state.redlineOpen) {
    panel.innerHTML = '';
    return;
  }
  if (!red.length) {
    panel.innerHTML = '<div class="empty">没有红线节点</div>';
    return;
  }
  panel.innerHTML = `<div class="redline-head"><span>PRD 红线（本期不做 · 点击看详情与 PRD）</span><button class="redline-close" data-redline-close title="关闭">×</button></div>` +
    red.map((n) => {
      const refs = n.prd_refs || [];
      const preview = refs.slice(0, 2).map((r) => '@' + esc(r)).join(' ');
      const more = refs.length > 2 ? ` +${refs.length - 2}` : '';
      const countLabel = refs.length ? `${refs.length} 段` : '无锚点';
      const selCls = n.id === state.selectedNode ? ' selected' : '';
      return `<div class="redline-item${selCls}" data-redline-id="${esc(n.id)}" title="点击在右侧查看全部 ${refs.length} 条锚点与详情，并跳转左侧 PRD">
        <div class="redline-row"><span class="redline-title">${esc(n.title)}</span><span class="redline-count">${esc(countLabel)}</span></div>
        ${n.description ? `<div class="redline-desc">${esc(n.description)}</div>` : ''}
        <span class="redline-refs">${preview ? preview + esc(more) : '无锚点'}</span>
      </div>`;
    }).join('');
}

function locateNode(id, opts) {
  const n = findNode(id);
  if (!n) {
    return false;
  }
  commitHoverPeek();
  if (opts && opts.openRight && state.diffCollapsed) {
    setPaneCollapsed('diff', false);
  }
  if (canvasNode(n.id)) {
    selectNode(n.id, { center: true });
  } else if (isPrerequisiteNode(n)) {
    focusExternalNode(n);
  } else if (n.scope === 'out_of_scope') {
    focusRedlineNode(n);
  } else {
    selectNode(n.id, { center: false });
  }
  return true;
}

function humanActions() {
  return (state.snap && Array.isArray(state.snap.human_actions)) ? state.snap.human_actions : [];
}

function renderHumanInbox() {
  const items = humanActions();
  const btn = $('btn-human-inbox');
  if (btn) {
    btn.classList.toggle('hidden', !items.length);
    btn.classList.toggle('active', state.humanInboxOpen && items.length > 0);
    btn.textContent = `阻塞与暂停 (${items.length})`;
  }
  const panel = $('human-inbox-panel');
  if (!panel) {
    return;
  }
  const show = state.humanInboxOpen && items.length > 0;
  panel.classList.toggle('hidden', !show);
  if (!show) {
    panel.innerHTML = '';
    return;
  }
  panel.innerHTML = `<div class="inbox-head"><span>异常待确认（${items.length} 项 · 提案 / 熔断 / 暂停，点击定位节点）</span><span class="inbox-head-actions"><button class="redline-close" data-inbox-close title="关闭">×</button></span></div>` +
    items.map((it) => {
      const tagHtml = (it.tags || []).map((t) => `<span class="inbox-tag kind-${esc(t.kind)}">${esc(t.label)}</span>`).join('');
      const title = it.title || it.node_id;
      return `<div class="inbox-row" data-inbox-node="${esc(it.node_id)}" title="点击定位「${esc(title)}」（${esc(it.node_id)}）并核对详情">
        <div class="inbox-title">${tagHtml}<b>${esc(title)}</b><span class="badge">${esc(statusLabel(it.status))}</span><span class="badge">${esc(it.node_id)}</span></div>
        <div class="inbox-msg">${esc(it.reason || '')}</div>
      </div>`;
    }).join('');
}

function searchNodes(query) {
  const q = String(query || '').trim().toLowerCase();
  if (!q) {
    return [];
  }
  const hits = [];
  for (const n of allNodes()) {
    const id = String(n.id || '').toLowerCase();
    const title = String(n.title || '').toLowerCase();
    const desc = String(n.description || '').toLowerCase();
    const refs = (n.prd_refs || []).join(' ').toLowerCase();
    const tags = (n.tags || []).join(' ').toLowerCase();
    let score = 0;
    if (id === q || title === q) {
      score = 100;
    } else if (title.includes(q)) {
      score = 80;
    } else if (id.includes(q)) {
      score = 70;
    } else if (refs.includes(q) || tags.includes(q) || desc.includes(q)) {
      score = 40;
    }
    if (score > 0) {
      hits.push({ node: n, score });
    }
  }
  hits.sort((a, b) => b.score - a.score || String(a.node.title || '').localeCompare(String(b.node.title || '')));
  return hits.slice(0, 12).map((h) => h.node);
}

function renderDagSearchResults() {
  const box = $('dag-search-results');
  if (!box) {
    return;
  }
  const q = String(state.dagSearch || '').trim();
  if (!q) {
    box.classList.add('hidden');
    box.innerHTML = '';
    return;
  }
  const hits = searchNodes(q);
  box.classList.remove('hidden');
  if (!hits.length) {
    box.innerHTML = `<div class="dag-search-empty">未找到匹配「${esc(q)}」的节点</div>`;
    return;
  }
  box.innerHTML = hits.map((n) => `<button class="dag-search-item" data-search-node="${esc(n.id)}" title="${esc(n.title)} (${esc(n.id)})">
    <span class="dag-search-row"><span class="dag-search-title">${esc(n.title || n.id)}</span><span class="badge">${esc(scopeLabel(n.scope))} · ${esc(statusLabel(n.status))}</span>${n.stale ? '<span class="inbox-tag kind-stale">需重核</span>' : ''}</span>
    <span class="dag-search-meta">${esc(n.id)}${(n.prd_refs && n.prd_refs.length) ? ' · ' + esc(n.prd_refs.slice(0, 2).join(', ')) : ''}</span>
  </button>`).join('');
}

function renderDagWarnings() {
  const warns = (state.snap && state.snap.dag_warnings) || [];
  const btn = $('btn-dag-warnings');
  if (btn) {
    btn.classList.toggle('hidden', !warns.length);
    btn.classList.toggle('active', state.dagWarningsOpen && warns.length > 0);
    btn.textContent = `⚠ 异味 (${warns.length})`;
  }
  const panel = $('dag-warnings-panel');
  if (!panel) {
    return;
  }
  const show = state.dagWarningsOpen && warns.length > 0;
  panel.classList.toggle('hidden', !show);
  if (!show) {
    panel.innerHTML = '';
    return;
  }
  panel.innerHTML = `<div class="dag-warn-head"><span>DAG 结构异味告警（${warns.length} 条，点击条目直达节点）</span><button class="redline-close" data-warn-close title="关闭">×</button></div>` +
    warns.map((w) => `<div class="dag-warn-row" data-warn-node="${esc(w.node_id)}" title="点击跳转到 ${esc(w.node_id)}">
      <div class="dag-warn-title"><span class="dag-warn-code">${esc(w.code)}</span> <b>${esc(w.title || w.node_id)}</b> <span class="badge">${esc(w.node_id)}</span></div>
      <div class="dag-warn-msg">${esc(w.message)}</div>
    </div>`).join('');
}

function allConstraints() {
  if (state.snap && Array.isArray(state.snap.constraints)) {
    return state.snap.constraints;
  }
  const dag = state.snap && state.snap.dag;
  if (dag && Array.isArray(dag.constraints) && dag.constraints.length > 0) {
    return dag.constraints;
  }
  return [];
}

function constraintsForNode(n) {
  if (!n) {
    return [];
  }
  const tags = new Set((n.tags || []).map((t) => String(t).trim().toLowerCase()));
  return allConstraints().filter((c) => {
    if (c.scope !== 'partial') {
      return false;
    }
    if (Array.isArray(c.nodes) && c.nodes.includes(n.id)) {
      return true;
    }
    if (Array.isArray(c.tags) && c.tags.some((t) => tags.has(String(t).trim().toLowerCase()))) {
      return true;
    }
    return false;
  });
}

function renderPrinciplesBtn() {
  const btn = $('btn-principles');
  if (!btn) {
    return;
  }
  const items = allConstraints();
  btn.textContent = items.length > 0 ? `约束 (${items.length})` : '约束';
}

function openPrinciplesPopup(rect, opts) {
  closePopup();
  const options = opts || {};
  const items = allConstraints().map((c) => ({
    id: c.id || '',
    scope: c.scope === 'partial' ? 'partial' : 'global',
    nodes: Array.isArray(c.nodes) ? [...c.nodes] : [],
    tags: Array.isArray(c.tags) ? [...c.tags] : [],
    rule: String(c.rule || ''),
    avoid: String(c.avoid || ''),
    forbid_globs: Array.isArray(c.forbid_globs) ? [...c.forbid_globs] : [],
  }));
  const MAX_ITEMS = 24;
  const MAX_GLOBAL = 8;
  const MAX_LEN = 160;
  let editingIdx = options.editId ? items.findIndex((x) => x.id === options.editId) : -1;
  const initScope = options.defaultScope === 'partial' ? 'partial' : 'global';
  const initNodeHint = options.defaultNodeId !== undefined ? String(options.defaultNodeId || '') : (state.selectedNode || '');
  const div = document.createElement('div');
  div.className = 'popup principles-popup';
  const parseCsv = (raw) => String(raw || '').split(',').map((s) => s.trim()).filter(Boolean);
  const renderRow = (c, idx, orderNo) => {
    if (idx === editingIdx) {
      const isPartial = c.scope === 'partial';
      return `<div class="principle-row editing" style="flex-direction:column;align-items:stretch;gap:4px">
        <div style="display:flex;gap:6px">
          <select id="pr-edit-scope" style="width:92px">
            <option value="global" ${!isPartial ? 'selected' : ''}>全局</option>
            <option value="partial" ${isPartial ? 'selected' : ''}>局部</option>
          </select>
          <input id="pr-edit-nodes" class="principle-edit-input" value="${esc((c.nodes || []).join(', '))}" placeholder="适用节点ID（逗号分隔）" style="flex:1;${isPartial ? '' : 'display:none'}">
          <input id="pr-edit-tags" class="principle-edit-input" value="${esc((c.tags || []).join(', '))}" placeholder="适用标签（逗号分隔）" style="flex:1;${isPartial ? '' : 'display:none'}">
        </div>
        <input id="pr-edit-input" class="principle-edit-input" value="${esc(c.rule)}" maxlength="${MAX_LEN}" placeholder="✔ 选定路径/规则（≤${MAX_LEN}字）">
        <input id="pr-edit-avoid" class="principle-edit-input" value="${esc(c.avoid || '')}" maxlength="${MAX_LEN}" placeholder="✘ 已剪枝路径（与禁改路径至少填一项）">
        <input id="pr-edit-forbid" class="principle-edit-input" value="${esc((c.forbid_globs || []).join(', '))}" placeholder="⛔ 禁改路径 glob，逗号分隔（如 api:legacy/**）">
        <div style="display:flex;gap:6px;justify-content:flex-end">
          <button class="primary principle-btn" data-pr-edit-save="${idx}">保存</button>
          <button class="principle-btn" data-pr-edit-cancel>取消</button>
        </div>
      </div>`;
    }
    const nodeLinks = (c.nodes || []).map((nid) => {
      const nd = findNode(nid);
      const label = nd ? `${nd.title} (${nid})` : nid;
      return `<button class="badge" data-pr-jump-node="${esc(nid)}" title="跳转到节点 ${esc(label)}" style="cursor:pointer">${esc(nid)}</button>`;
    }).join(' ');
    const tagBadges = (c.tags || []).map((t) => `<span class="badge">#${esc(t)}</span>`).join(' ');
    const scopeLine = c.scope === 'partial'
      ? `${nodeLinks}${nodeLinks && tagBadges ? ' ' : ''}${tagBadges}`
      : '<span class="badge">全局</span>';
    const metaLine = [
      c.avoid ? `✘ 剪枝：${esc(c.avoid)}` : '',
      (c.forbid_globs && c.forbid_globs.length) ? `⛔ 禁改：${esc(c.forbid_globs.join(', '))}` : '',
    ].filter(Boolean).join(' · ');
    return `<div class="principle-row">
      <span class="principle-idx">${orderNo}.</span>
      <div class="principle-text" data-pr-edit="${idx}" title="点击修改该条约束">
        <div>${scopeLine} ${esc(c.rule)}</div>
        ${metaLine ? `<div style="font-size:11px;opacity:.78;margin-top:2px">${metaLine}</div>` : ''}
      </div>
      <span class="principle-actions">
        <button class="principle-edit-btn" data-pr-edit="${idx}">编辑</button>
        <button class="principle-del-btn" data-pr-del="${idx}">删除</button>
      </span>
    </div>`;
  };
  const renderBody = () => {
    const globalEntries = items.map((c, idx) => ({ c, idx })).filter((x) => x.c.scope !== 'partial');
    const partialEntries = items.map((c, idx) => ({ c, idx })).filter((x) => x.c.scope === 'partial');
    let listHtml = '';
    if (!items.length) {
      listHtml = '<div class="empty">暂无路径剪枝约束。仅在多条技术实现路径可达时使用（须填「剪枝路径」或「禁改 glob」）；业务拍板请挂节点 <code>decision</code>，临时暂停请用节点 <code>hold</code>。</div>';
    } else {
      listHtml += `<div class="section-title" style="margin:2px 0 4px">全局约束（${globalEntries.length}/${MAX_GLOBAL} · 注入全图每个节点）</div>`;
      listHtml += globalEntries.length
        ? globalEntries.map((x, i) => renderRow(x.c, x.idx, i + 1)).join('')
        : '<div class="muted" style="font-size:11px;padding:2px 0 6px">（无全局约束）</div>';
      listHtml += `<div class="section-title" style="margin:8px 0 4px">局部约束（${partialEntries.length} · 仅注入指定节点/标签）</div>`;
      listHtml += partialEntries.length
        ? partialEntries.map((x, i) => renderRow(x.c, x.idx, i + 1)).join('')
        : '<div class="muted" style="font-size:11px;padding:2px 0 4px">（无局部约束；也可在右侧节点详情直接点「+ 挂约束」）</div>';
    }
    div.innerHTML = `<button class="close" data-close>×</button>
      <h4>路径剪枝约束 <span class="badge">全局 ${globalEntries.length}/${MAX_GLOBAL} · 共 ${items.length}/${MAX_ITEMS}</span></h4>
      <div class="principle-hint">唯一职责：多路径技术剪枝（必含 <code>✘ 剪枝</code> 或 <code>⛔ 禁改</code>）。业务口径拍板请挂节点 <code>decision</code>，勿重复抄入约束。</div>
      <div class="principle-list">${listHtml}</div>
      <div class="principle-add-row" style="flex-direction:column;align-items:stretch;gap:6px">
        <div style="display:flex;gap:6px">
          <select id="pr-new-scope" style="width:92px">
            <option value="global" ${initScope === 'global' ? 'selected' : ''}>全局</option>
            <option value="partial" ${initScope === 'partial' ? 'selected' : ''}>局部</option>
          </select>
          <input id="pr-new-nodes" placeholder="适用节点ID（逗号分隔）" value="${esc(initNodeHint)}" style="flex:1;${initScope === 'partial' ? '' : 'display:none'}">
          <input id="pr-new-tags" placeholder="或适用标签（逗号分隔）" style="flex:1;${initScope === 'partial' ? '' : 'display:none'}">
        </div>
        <input id="pr-new-input" placeholder="✔ 选定路径/硬规则（≤${MAX_LEN}字）" ${items.length >= MAX_ITEMS ? 'disabled' : ''}>
        <input id="pr-new-avoid" placeholder="✘ 已剪枝的错路/反模式（与禁改路径至少填一项）" ${items.length >= MAX_ITEMS ? 'disabled' : ''}>
        <div style="display:flex;gap:6px">
          <input id="pr-new-forbid" placeholder="⛔ 禁改路径 glob（如 api:legacy/**）" style="flex:1" ${items.length >= MAX_ITEMS ? 'disabled' : ''}>
          <button class="primary" data-pr-add ${items.length >= MAX_ITEMS ? 'disabled' : ''}>添加</button>
        </div>
      </div>`;
    div.querySelector('[data-close]').onclick = closePopup;
    const scopeSel = div.querySelector('#pr-new-scope');
    const nodesInp = div.querySelector('#pr-new-nodes');
    const tagsInp = div.querySelector('#pr-new-tags');
    if (scopeSel && nodesInp) {
      const syncScope = () => {
        const show = selectValue(scopeSel, initScope) === 'partial' ? '' : 'none';
        nodesInp.style.display = show;
        if (tagsInp) tagsInp.style.display = show;
      };
      scopeSel.onchange = syncScope;
      syncScope();
    }
    const editScopeSel = div.querySelector('#pr-edit-scope');
    const editNodesInp = div.querySelector('#pr-edit-nodes');
    const editTagsInp = div.querySelector('#pr-edit-tags');
    if (editScopeSel && editNodesInp) {
      const syncEditScope = () => {
        const show = selectValue(editScopeSel, 'global') === 'partial' ? '' : 'none';
        editNodesInp.style.display = show;
        if (editTagsInp) editTagsInp.style.display = show;
      };
      editScopeSel.onchange = syncEditScope;
    }
    const save = () => {
      if (state.snap) {
        state.snap.constraints = items.map((c) => ({ ...c }));
        if (state.snap.dag) {
          state.snap.dag.constraints = items.map((c) => ({ ...c }));
        }
      }
      renderPrinciplesBtn();
      renderRight();
      post({ type: 'constraint.save', constraints: items.map((c) => ({ ...c })) });
      renderBody();
    };
    const commitEdit = (idx) => {
      const inp = div.querySelector('#pr-edit-input');
      const avoidInp = div.querySelector('#pr-edit-avoid');
      const forbidInp = div.querySelector('#pr-edit-forbid');
      const rule = String((inp && inp.value) || '').trim();
      const avoid = String((avoidInp && avoidInp.value) || '').trim();
      const forbids = parseCsv(forbidInp && forbidInp.value);
      if (!rule) {
        showToast('约束规则不能为空', 'error');
        return;
      }
      if (Array.from(rule).length > MAX_LEN) {
        showToast(`单条约束不能超过 ${MAX_LEN} 字`, 'error');
        return;
      }
      if (!avoid && forbids.length === 0) {
        showToast('请至少填写「剪枝路径」或「禁改 glob」之一（业务拍板请挂节点 decision）', 'error');
        return;
      }
      const nextScope = editScopeSel
        ? (selectValue(editScopeSel, items[idx].scope || 'global') === 'partial' ? 'partial' : 'global')
        : (items[idx].scope || 'global');
      const nextNodes = nextScope === 'partial' ? parseCsv(editNodesInp && editNodesInp.value) : [];
      const nextTags = nextScope === 'partial' ? parseCsv(editTagsInp && editTagsInp.value) : [];
      if (nextScope === 'partial' && nextNodes.length === 0 && nextTags.length === 0) {
        showToast('局部约束请至少填写一个适用节点 ID 或标签', 'error');
        return;
      }
      if (nextScope === 'global' && items[idx].scope === 'partial') {
        const curGlobal = items.filter((x) => x.scope !== 'partial').length;
        if (curGlobal >= MAX_GLOBAL) {
          showToast(`全局约束最多保留 ${MAX_GLOBAL} 条，请先合并或保持为局部约束`, 'error');
          return;
        }
      }
      editingIdx = -1;
      items[idx] = {
        ...items[idx],
        scope: nextScope,
        nodes: nextNodes,
        tags: nextTags,
        rule,
        avoid,
        forbid_globs: forbids,
      };
      save();
    };
    const editInp = div.querySelector('#pr-edit-input');
    if (editInp) {
      editInp.focus();
      editInp.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          commitEdit(editingIdx);
        } else if (e.key === 'Escape') {
          e.preventDefault();
          e.stopPropagation();
          editingIdx = -1;
          renderBody();
        }
      });
    }
    const saveEditBtn = div.querySelector('[data-pr-edit-save]');
    if (saveEditBtn) saveEditBtn.onclick = () => commitEdit(Number(saveEditBtn.dataset.prEditSave));
    const cancelEditBtn = div.querySelector('[data-pr-edit-cancel]');
    if (cancelEditBtn) cancelEditBtn.onclick = () => { editingIdx = -1; renderBody(); };
    for (const jumpBtn of div.querySelectorAll('[data-pr-jump-node]')) {
      jumpBtn.onclick = (ev) => {
        ev.stopPropagation();
        const nid = jumpBtn.dataset.prJumpNode;
        closePopup();
        if (nid && findNode(nid)) {
          selectNode(nid, { center: true });
        }
      };
    }
    for (const el of div.querySelectorAll('[data-pr-edit]')) {
      el.onclick = () => { editingIdx = Number(el.dataset.prEdit); renderBody(); };
    }
    const addItem = () => {
      const inp = div.querySelector('#pr-new-input');
      const avoidInp = div.querySelector('#pr-new-avoid');
      const forbidInp = div.querySelector('#pr-new-forbid');
      const rule = String((inp && inp.value) || '').trim();
      const avoid = String((avoidInp && avoidInp.value) || '').trim();
      const forbids = parseCsv(forbidInp && forbidInp.value);
      if (!rule) return;
      if (Array.from(rule).length > MAX_LEN) {
        showToast(`单条约束不能超过 ${MAX_LEN} 字`, 'error');
        return;
      }
      if (!avoid && forbids.length === 0) {
        showToast('请至少填写「剪枝路径」或「禁改 glob」之一（业务拍板请挂节点 decision）', 'error');
        return;
      }
      if (items.length >= MAX_ITEMS) {
        showToast(`约束最多保留 ${MAX_ITEMS} 条`, 'error');
        return;
      }
      const scope = selectValue(scopeSel, initScope) === 'partial' ? 'partial' : 'global';
      if (scope === 'global') {
        const curGlobal = items.filter((x) => x.scope !== 'partial').length;
        if (curGlobal >= MAX_GLOBAL) {
          showToast(`全局约束最多保留 ${MAX_GLOBAL} 条，请改为局部约束或先合并`, 'error');
          return;
        }
      }
      const nodes = scope === 'partial' ? parseCsv(nodesInp && nodesInp.value) : [];
      const tags = scope === 'partial' ? parseCsv(tagsInp && tagsInp.value) : [];
      if (scope === 'partial' && nodes.length === 0 && tags.length === 0) {
        showToast('局部约束请至少填写一个适用节点 ID 或标签', 'error');
        return;
      }
      editingIdx = -1;
      items.push({
        scope,
        nodes,
        tags,
        rule,
        avoid,
        forbid_globs: forbids,
      });
      save();
    };
    const addBtn = div.querySelector('[data-pr-add]');
    if (addBtn) addBtn.onclick = addItem;
    const inp = div.querySelector('#pr-new-input');
    if (inp) {
      inp.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          addItem();
        }
      });
    }
    for (const btn of div.querySelectorAll('[data-pr-del]')) {
      btn.onclick = () => {
        const i = Number(btn.dataset.prDel);
        if (i >= 0 && i < items.length) {
          items.splice(i, 1);
          if (editingIdx === i) editingIdx = -1;
          else if (editingIdx > i) editingIdx--;
          save();
        }
      };
    }
  };
  renderBody();
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? Math.max(12, rect.left - 180) : 260, rect ? rect.bottom + 6 : 48);
  state.popup = div;
  const inp = div.querySelector('#pr-new-input');
  if (inp && !inp.disabled) {
    inp.focus();
  }
}

function renderExternalFocus() {
  const el = $('external-focus');
  if (!el) {
    return;
  }
  const active = activeExternal();
  const n = active ? findNode(active) : null;
  if (!n) {
    el.classList.add('hidden');
    el.innerHTML = '';
    return;
  }
  const edges = downstreamOfPrerequisite(n.id);
  const edgeHtml = edges.map((e) => {
    const to = findNode(e.to);
    return `<button class="focus-edge ${esc(e.kind)}" data-focus-edge="${esc(e.id)}" title="${esc(e.note || '点击修改边')}">→ ${esc(to ? to.title : e.to)}<span class="kind">${esc(e.kind)}</span>${e.note ? ` · ${esc(e.note)}` : ''}</button>`;
  }).join('') || '<span class="muted">该前置节点没有指向我方节点的出边</span>';
  el.classList.remove('hidden');
  const label = isTodoNode(n) ? `TODO（${todoKindLabel(n)}）：` : '前置：';
  el.innerHTML = `<span class="focus-title">${esc(label)}${esc(n.title)}</span>${edgeHtml}`;
}

function applyExternalHighlight() {
  const active = activeExternal();
  const linked = new Set();
  if (active) {
    for (const e of downstreamOfPrerequisite(active)) {
      linked.add(e.to);
    }
  }
  const anchorSet = new Set(state.hoverAnchorLinkedNodes.length ? state.hoverAnchorLinkedNodes : (state.anchorLinkedNodes || []));
  let anchorOnCanvas = false;
  let anchorExternal = false;
  for (const id of anchorSet) {
    const n = findNode(id);
    if (!n) {
      continue;
    }
    if (isPrerequisiteNode(n)) {
      anchorExternal = true;
      for (const e of downstreamOfPrerequisite(n.id)) {
        linked.add(e.to);
      }
    } else if (isMainNode(n)) {
      anchorOnCanvas = true;
    }
  }
  const sel = findNode(state.selectedNode);
  const selOnCanvas = !!(sel && isCanvasNodeId(sel.id));
  const neighbors = new Set();
  if (selOnCanvas && !active) {
    for (const e of allEdges()) {
      if (e.from === sel.id) {
        neighbors.add(e.to);
      } else if (e.to === sel.id) {
        neighbors.add(e.from);
      }
    }
  }
  const focus = !!active || anchorOnCanvas || anchorExternal || selOnCanvas;
  for (const el of document.querySelectorAll('.dag-node')) {
    const id = el.dataset.node;
    const onExt = linked.has(id);
    const onAnchor = anchorSet.has(id);
    const isSel = selOnCanvas && id === sel.id && !active;
    const onNeighbor = !active && neighbors.has(id) && !isSel && !onAnchor;
    el.classList.toggle('ext-linked', onExt);
    el.classList.toggle('neighbor-linked', onNeighbor);
    el.classList.toggle('anchor-linked', onAnchor);
    el.classList.toggle('dimmed', focus && !onExt && !onAnchor && !isSel && !onNeighbor && id !== active);
  }
  for (const el of document.querySelectorAll('#dag-edges path.edge, #dag-edges .mock-pill')) {
    if (!focus) {
      el.classList.remove('edge-highlighted', 'edge-dimmed');
      continue;
    }
    const from = el.dataset.from;
    const to = el.dataset.to;
    let hi = false;
    if (active) {
      hi = from === active || to === active || (linked.has(from) && linked.has(to));
    } else if (selOnCanvas) {
      hi = from === sel.id || to === sel.id;
    } else if (anchorOnCanvas) {
      hi = anchorSet.has(from) || anchorSet.has(to);
    } else if (anchorExternal) {
      hi = linked.has(from) && linked.has(to);
    }
    el.classList.toggle('edge-highlighted', hi);
    el.classList.toggle('edge-dimmed', !hi);
  }
  const selExt = new Set();
  if (sel) {
    for (const e of prerequisiteInEdges(sel.id)) {
      selExt.add(e.from);
    }
  }
  for (const el of document.querySelectorAll('.dock-card')) {
    const id = el.dataset.extId;
    el.classList.toggle('active-self', id === active);
    el.classList.toggle('linked', id === active || selExt.has(id));
    el.classList.toggle('anchor-linked', anchorSet.has(id));
  }
  for (const el of document.querySelectorAll('[data-redline-id]')) {
    el.classList.toggle('anchor-linked', anchorSet.has(el.dataset.redlineId));
  }
  renderExternalFocus();
}

function handlePrerequisiteDone(id) {
  const n = findNode(id);
  if (!n) {
    return;
  }
  if (n.status === 'done') {
    post({ type: 'node.update', id, patch: { status: 'pending' } });
    return;
  }
  const mocked = downstreamOfPrerequisite(id).filter((e) => e.kind === 'mocked');
  if (!mocked.length) {
    post({ type: 'done', id });
    return;
  }
  openUnmockConfirm(n, mocked);
}

function openUnmockConfirm(n, mocked) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup unmock-popup';
  const rows = mocked.map((e) => {
    const to = findNode(e.to);
    return `<li>${esc(e.id)} → ${esc(to ? to.title : e.to)}${e.note ? `：${esc(e.note)}` : ''}</li>`;
  }).join('');
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>前置依赖已就绪：${esc(n.title)}</h4>
    <div class="unmock-hint">存在 ${mocked.length} 条 mocked 出边。是否同时切回 hard 并标下游 stale？</div>
    <ul class="unmock-list">${rows}</ul>
    <div class="row">
      <button data-only-done>仅标 Done（保留 Mock）</button>
      <button class="primary" data-unmock>Done + 拆 Mock</button>
    </div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, window.innerWidth / 2 - 170, 140);
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-only-done]').onclick = () => {
    closePopup();
    post({ type: 'done', id: n.id });
  };
  div.querySelector('[data-unmock]').onclick = () => {
    closePopup();
    post({ type: 'done', id: n.id, unmock: true });
  };
  state.popup = div;
}

/* ---------------- delete / ops ---------------- */

function requestDeleteNode(id) {
  const n = findNode(id);
  if (!n) {
    return;
  }
  const owned = bindingsFor(id);
  if (!owned.length) {
    post({ type: 'node.delete', id });
    showToast('节点已删除；Ctrl+Z / Cmd+Z 可一键还原', 'info');
    return;
  }
  openDeleteConfirm(n, owned);
}

function openDeleteConfirm(n, bindings) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup delete-popup';
  const rows = bindings.slice(0, 6).map((b) => `<li>${esc(b.id)} ${esc(b.repo)}:${esc(b.file)}::${esc(b.symbol)}</li>`).join('');
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>删除节点：${esc(n.title)}</h4>
    <div class="unmock-hint">该节点仍有 ${bindings.length} 条 bindings。误删会丢失代码归属，请选择处理方式：</div>
    <ul class="unmock-list">${rows}${bindings.length > 6 ? '<li>…</li>' : ''}</ul>
    <div class="row">
      <button data-deprecate>标为废弃（保留 To-Delete）</button>
      <button class="danger" data-force-delete>强制删除（连同 bindings）</button>
    </div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, window.innerWidth / 2 - 170, 150);
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-deprecate]').onclick = () => {
    closePopup();
    post({ type: 'node.deprecate', id: n.id, reason: '看板删除时改为废弃' });
  };
  div.querySelector('[data-force-delete]').onclick = () => {
    closePopup();
    post({ type: 'node.delete', id: n.id, force: true });
    showToast('节点与 bindings 已强制删除；Ctrl+Z / Cmd+Z 可一键还原', 'info');
  };
  state.popup = div;
}

function openSummaryPopup() {
  closePopup();
  const snap = state.snap || {};
  const buckets = (snap.check && snap.check.buckets) || {};
  const nodeStats = (snap.check && snap.check.node_stats) || {};
  const attrByBID = Object.create(null);
  const attrByKey = Object.create(null);
  for (const e of (buckets.attributed || [])) {
    const k = `${e.repo || ''}:${e.file || ''}::${e.symbol || ''}`;
    if (!attrByKey[k]) {
      attrByKey[k] = e;
    }
    for (const bid of (e.binding_ids || [])) {
      if (bid && !attrByBID[bid]) {
        attrByBID[bid] = e;
      }
    }
  }
  const hasAudit = Array.isArray(buckets.attributed) || (Array.isArray(snap.check && snap.check.repos) && snap.check.repos.length > 0);
  const allBindings = snap.bindings || [];

  const mineNodes = allNodes().filter((n) => n && n.scope === 'mine' && n.status !== 'deprecated');
  const statusRank = (s) => {
    switch (s) {
      case 'changes_requested': return 0;
      case 'implemented': return 1;
      case 'in_progress':
      case 'mocked': return 2;
      case 'reviewed': return 3;
      case 'done': return 4;
      default: return 5;
    }
  };
  let totalAdd = 0;
  let totalDel = 0;
  let doneCount = 0;
  let staleCount = 0;
  let mockTotal = 0;
  const rows = mineNodes.map((n) => {
    const st = nodeStats[n.id] || { added: 0, deleted: 0, files: 0 };
    const added = st.added || 0;
    const deleted = st.deleted || 0;
    const files = st.files || 0;
    totalAdd += added;
    totalDel += deleted;
    if (n.status === 'done') doneCount++;
    if (n.stale) staleCount++;
    const mocks = (n.self_mocks || []).filter((m) => !m.resolved).length;
    mockTotal += mocks;
    const openNotes = (n.review_notes || []).filter((r) => r.status === 'open').length;

    const highlights = [];
    const whySeen = new Set();
    const repoSeen = new Set();
    let changedSyms = 0;
    for (const b of allBindings) {
      if (b.node_id !== n.id) continue;
      const hit = (b.id && attrByBID[b.id]) || attrByKey[`${b.repo || ''}:${b.file || ''}::${b.symbol || ''}`];
      if (hasAudit && !hit) continue;
      changedSyms++;
      if (b.repo) repoSeen.add(b.repo);
      const w = String(b.why || '').trim();
      if (w && !whySeen.has(w)) {
        whySeen.add(w);
        highlights.push(w);
      }
    }
    return {
      node: n,
      added,
      deleted,
      files,
      changedSyms,
      repos: Array.from(repoSeen).sort(),
      highlights: highlights.slice(0, 4),
      mocks,
      openNotes,
      hasDiff: added > 0 || deleted > 0 || files > 0 || changedSyms > 0,
      needsAttention: !!(n.stale || n.status === 'implemented' || n.status === 'changes_requested' || openNotes > 0),
    };
  }).sort((a, b) => {
    const ra = statusRank(a.node.status);
    const rb = statusRank(b.node.status);
    if (ra !== rb) return ra - rb;
    if (a.hasDiff !== b.hasDiff) return a.hasDiff ? -1 : 1;
    return String(a.node.title || '').localeCompare(String(b.node.title || ''));
  });

  const orphanCount = (buckets.orphan || []).length;
  const toDeleteCount = (buckets.to_delete || []).length;
  let activeFilter = 'all';

  const div = document.createElement('div');
  div.className = 'popup summary-popup';

  const render = () => {
    const filtered = rows.filter((r) => {
      if (activeFilter === 'changed') return r.hasDiff;
      if (activeFilter === 'attention') return r.needsAttention;
      if (activeFilter === 'done') return r.node.status === 'done';
      return true;
    });
    const counts = {
      all: rows.length,
      changed: rows.filter((r) => r.hasDiff).length,
      attention: rows.filter((r) => r.needsAttention).length,
      done: doneCount,
    };
    const cardsHtml = filtered.length
      ? filtered.map((r) => {
          const n = r.node;
          const chips = [`<span class="chip">${esc(statusLabel(n.status))}</span>`];
          if (n.stale) chips.push('<span class="chip stale">待复核</span>');
          if (r.openNotes) chips.push(`<span class="chip">${r.openNotes} 批注</span>`);
          if (r.mocks) chips.push(`<span class="chip mock">mock ${r.mocks}</span>`);
          const statHtml = r.hasDiff
            ? `<span class="stat"><span class="add">+${r.added}</span> <span class="del">-${r.deleted}</span>${r.files ? ` <span class="muted">(${r.files} 文件)</span>` : ''}</span>`
            : '<span class="muted">暂无改动</span>';
          let bodyHtml = '';
          if (n.summary) {
            bodyHtml = `<div class="summary-card-text">${esc(n.summary)}</div>`;
          } else if (r.highlights.length) {
            bodyHtml = `<ul class="summary-card-bullets">${r.highlights.map((h) => `<li>${esc(h)}</li>`).join('')}</ul><div class="summary-card-hint">以上摘自已归属改动原因；可在节点编辑或下轮推进中补充「改动导读」</div>`;
          } else if (n.description) {
            bodyHtml = `<div class="summary-card-hint">${esc(n.description)}</div>`;
          }
          return `<div class="summary-card" data-summary-node="${esc(n.id)}" title="点击关闭总览并定位到该节点与详细 Diff">
            <div class="summary-card-head">
              <div class="summary-card-title"><b>${esc(n.title)}</b> <span class="badge">${esc(n.id)}</span> ${chips.join(' ')}</div>
              <div class="summary-card-stat">${statHtml}</div>
            </div>
            ${bodyHtml}
          </div>`;
        }).join('')
      : '<div class="empty">当前筛选条件下没有节点。</div>';

    div.innerHTML = `<button class="close" data-close>×</button>
      <h4>📋 需求代码现状总览</h4>
      <div class="summary-kpi">
        <span>进度 <b>${doneCount}/${rows.length}</b></span>
        <span>真实改动 <span class="add">+${totalAdd}</span> <span class="del">-${totalDel}</span></span>
        ${staleCount ? `<span>需重核 <b>${staleCount}</b></span>` : ''}
        ${orphanCount ? `<span>未归属 <b>${orphanCount}</b></span>` : ''}
        ${toDeleteCount ? `<span>残骸 <b>${toDeleteCount}</b></span>` : ''}
        ${mockTotal ? `<span>Mock <b>${mockTotal}</b></span>` : ''}
      </div>
      <div class="summary-filters">
        <button class="dock-pill ${activeFilter === 'all' ? 'active' : ''}" data-sf="all">全部 (${counts.all})</button>
        <button class="dock-pill ${activeFilter === 'changed' ? 'active' : ''}" data-sf="changed">已有改动 (${counts.changed})</button>
        <button class="dock-pill ${activeFilter === 'attention' ? 'active' : ''}" data-sf="attention">待审 / 需重核 (${counts.attention})</button>
        <button class="dock-pill ${activeFilter === 'done' ? 'active' : ''}" data-sf="done">已完结 (${counts.done})</button>
      </div>
      <div class="summary-list">${cardsHtml}</div>`;

    div.querySelector('[data-close]').onclick = closePopup;
    div.querySelectorAll('[data-sf]').forEach((b) => {
      b.onclick = () => {
        activeFilter = b.dataset.sf || 'all';
        render();
      };
    });
    div.querySelectorAll('[data-summary-node]').forEach((card) => {
      card.onclick = () => {
        const nid = card.dataset.summaryNode;
        closePopup();
        if (nid) {
          locateNode(nid, { openRight: true });
        }
      };
    });
  };

  $('popup-layer').appendChild(div);
  render();
  const w = Math.min(720, Math.max(460, window.innerWidth - 80));
  div.style.width = `${w}px`;
  positionPopup(div, Math.max(24, (window.innerWidth - w) / 2), 68);
  state.popup = div;
}

