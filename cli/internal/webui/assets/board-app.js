// ReqBoard UI Module 6/6: editors/popups, launcher menu, DOM events & bootstrap
'use strict';

/* ---------------- popups ---------------- */

function mainCanvasChoices() {
  return allNodes()
    .filter((n) => isMainNode(n) && n.status !== 'deprecated')
    .sort((a, b) => String(a.title).localeCompare(String(b.title)));
}

function openTodoAdd(rect) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup todo-add-popup';
  const choices = mainCanvasChoices();
  const blocks = choices.map((n) => `<label class="todo-block-row">
      <input type="checkbox" value="${esc(n.id)}">
      <span>${esc(n.title)}</span><span class="muted">${esc(n.id)}</span>
    </label>`).join('') || '<div class="empty">暂无可关联的我方节点；不阻塞代码的人类备忘请记入右上角「☑ 清单」</div>';
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>新增前置 TODO</h4>
    <label>标题</label><input id="todo-title" placeholder="如 DDL: issues add priority_level">
    <label>类型</label><select id="todo-kind">
      <option value="ddl">DDL</option>
      <option value="gateway">网关</option>
      <option value="flag">Flag</option>
      <option value="other">其他</option>
    </select>
    <label>备注（可选）</label><input id="todo-note" placeholder="如 上线前执行 / 网关白名单">
    <label>阻塞的下游我方节点（请勾选；不阻塞代码的人类备忘请记入右上角「☑ 清单」）</label>
    <div class="todo-blocks">${blocks}</div>
    <div class="row"><button data-cancel>取消</button><button class="primary" data-create>创建</button></div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? rect.left : window.innerWidth / 2 - 170, rect ? rect.bottom + 6 : 140);
  const submit = () => {
    const titleEl = div.querySelector('#todo-title');
    const title = titleEl ? titleEl.value.trim() : '';
    if (!title) {
      showToast('请填写 TODO 标题', 'error');
      if (titleEl) { titleEl.focus(); }
      return;
    }
    const selected = [...div.querySelectorAll('.todo-block-row input')]
      .filter((el) => el.checked)
      .map((el) => el.value);
    const noteEl = div.querySelector('#todo-note');
    post({
      type: 'todo.add',
      title,
      kind: selectValue(div.querySelector('#todo-kind'), 'other'),
      note: noteEl ? noteEl.value.trim() : '',
      blocks: selected,
    });
    closePopup();
    showToast('TODO 已创建' + (selected.length ? `，并连向 ${selected.length} 个下游节点` : ''), 'info');
  };
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-cancel]').onclick = closePopup;
  div.querySelector('[data-create]').onclick = submit;
  for (const id of ['todo-title', 'todo-note']) {
    div.querySelector('#' + id).addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        submit();
      }
    });
  }
  state.popup = div;
}

function openTodoEditor(n, rect) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup todo-edit-popup';
  const kind = todoKind(n);
  const blockStart = (n.tags || []).some((t) => String(t).toLowerCase().trim() === 'block-start');
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>编辑 TODO <span class="badge">${esc(n.id)}</span></h4>
    <label>标题</label><input id="te-title" value="${esc(n.title)}">
    <label>类型</label><select id="te-kind">
      <option value="ddl" ${kind === 'ddl' ? 'selected' : ''}>DDL</option>
      <option value="gateway" ${kind === 'gateway' ? 'selected' : ''}>网关</option>
      <option value="flag" ${kind === 'flag' ? 'selected' : ''}>Flag</option>
      <option value="other" ${kind === 'other' ? 'selected' : ''}>其他</option>
    </select>
    <label>备注</label><input id="te-note" value="${esc(n.description || '')}">
    <label class="checkline"><input type="checkbox" id="te-block-start" ${blockStart ? 'checked' : ''}> block-start（未完成时阻塞下游开工）</label>
    <div class="todo-edit-hint">点击卡片下方关联边胶囊可编辑 / 删除具体阻塞连线。</div>
    <div class="row"><button class="primary" data-save>保存</button><button class="danger" data-delete>删除</button></div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? rect.left : 220, rect ? rect.bottom + 6 : 150);
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-save]').onclick = () => {
    const title = div.querySelector('#te-title').value.trim();
    if (!title) {
      showToast('TODO 标题不能为空', 'error');
      return;
    }
    const tags = [selectValue(div.querySelector('#te-kind'), 'other')];
    for (const t of (n.tags || [])) {
      const v = String(t).toLowerCase().trim();
      if (v === 'ddl' || v === 'gateway' || v === 'flag' || v === 'other' || v === 'block-start') {
        continue;
      }
      tags.push(t);
    }
    if (div.querySelector('#te-block-start').checked) {
      tags.push('block-start');
    }
    post({
      type: 'node.update',
      id: n.id,
      patch: {
        title,
        description: div.querySelector('#te-note').value.trim(),
        tags,
      },
    });
    closePopup();
  };
  let confirmDelete = false;
  div.querySelector('[data-delete]').onclick = (e) => {
    if (!confirmDelete) {
      confirmDelete = true;
      e.target.textContent = '确认删除?';
      return;
    }
    closePopup();
    requestDeleteNode(n.id);
  };
  state.popup = div;
}

function openNodeEditor(n, rect) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup';
  const scopes = ['mine', 'collaborator', 'external', 'out_of_scope'];
  const statuses = ['pending', 'in_progress', 'mocked', 'implemented', 'changes_requested', 'reviewed'];
  if (statuses.indexOf(n.status) < 0) {
    statuses.unshift(n.status);
  }
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>${esc(n.title)} <span class="badge">${esc(n.id)}</span></h4>
    <label>标题</label><input id="ne-title" value="${esc(n.title)}">
    <label>描述</label><textarea id="ne-desc">${esc(n.description || '')}</textarea>
    <label>改动导读（summary · 改了什么 / 影响面 / 风险）</label><textarea id="ne-summary" placeholder="3~5 行中文导读，供看板置顶阅读，不污染代码注释">${esc(n.summary || '')}</textarea>
    <label>归属（scope）</label><select id="ne-scope">${scopes.map((s) => `<option value="${s}" ${n.scope === s ? 'selected' : ''}>${esc(scopeLabel(s))}</option>`).join('')}</select>
    <label>状态（status）</label><select id="ne-status">${statuses.map((s) => `<option value="${s}" ${n.status === s ? 'selected' : ''}>${esc(statusLabel(s))}</option>`).join('')}</select>
    <label>tags（逗号分隔）</label><input id="ne-tags" value="${esc((n.tags || []).join(', '))}">
    <label>PRD refs（逗号分隔）</label><input id="ne-refs" value="${esc((n.prd_refs || []).join(', '))}">
    ${(n.refs || []).length ? `<label>外部依据 / 拍板摘录</label>
    <div class="editor-refs">${(n.refs || []).map((r) => `<div class="ref-row">
      <span class="ref-kind kind-${esc(r.kind)}">${esc(refKindLabel(r.kind))}</span>
      <span class="ref-title">${esc(r.title)}</span>
      ${r.url ? `<a class="ref-url" href="${esc(r.url)}" data-ref-url="${esc(r.url)}">链接</a>` : ''}
      <button class="ref-remove" data-editor-ref-remove="${esc(r.id)}" title="删除该依据">×</button>
      ${r.quote ? `<div class="ref-quote">“${esc(r.quote)}”</div>` : ''}
    </div>`).join('')}</div>` : ''}
    <label class="checkline"><input type="checkbox" id="ne-hold" ${n.hold ? 'checked' : ''}> hold 暂停自动推进</label>
    <div class="row"><button class="primary" data-save>保存</button><button class="danger" data-deprecate>设 deprecated</button><button class="danger" data-delete>删除</button></div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? rect.right + 8 : 200, rect ? rect.top : 120);

  const val = (id) => div.querySelector('#' + id).value.trim();
  const checked = (id) => div.querySelector('#' + id).checked;
  const split = (id) => val(id).split(',').map((s) => s.trim()).filter(Boolean);
  const initial = { scope: n.scope, status: n.status };
  const patch = () => {
    const p = {
      title: val('ne-title'),
      description: val('ne-desc'),
      summary: val('ne-summary'),
      hold: checked('ne-hold'),
      tags: split('ne-tags'),
      prd_refs: split('ne-refs'),
    };
    if (val('ne-scope') !== initial.scope) { p.scope = val('ne-scope'); }
    if (val('ne-status') !== initial.status) { p.status = val('ne-status'); }
    return p;
  };
  let blurTimer = null;
  const cancelBlur = () => {
    if (blurTimer) {
      clearTimeout(blurTimer);
      blurTimer = null;
    }
  };
  state.popupCleanup = cancelBlur;
  const schedule = () => {
    cancelBlur();
    blurTimer = setTimeout(() => {
      blurTimer = null;
      if (state.popup !== div) {
        return;
      }
      post({ type: 'node.update', id: n.id, patch: patch() });
    }, 400);
  };
  div.querySelector('[data-save]').onclick = () => {
    cancelBlur();
    post({ type: 'node.update', id: n.id, patch: patch() });
    closePopup();
  };
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('#ne-scope').onchange = () => post({ type: 'node.update', id: n.id, patch: { scope: val('ne-scope') } });
  div.querySelector('#ne-status').onchange = () => post({ type: 'node.update', id: n.id, patch: { status: val('ne-status') } });
  div.querySelector('#ne-hold').onchange = () => post({ type: 'node.update', id: n.id, patch: { hold: checked('ne-hold') } });
  for (const id of ['ne-title', 'ne-desc', 'ne-summary', 'ne-tags', 'ne-refs']) {
    div.querySelector('#' + id).addEventListener('blur', schedule);
  }
  const dep = div.querySelector('[data-deprecate]');
  dep.onclick = () => {
    if (dep.dataset.confirm !== '1') {
      dep.dataset.confirm = '1';
      dep.textContent = '确认 deprecated?';
      return;
    }
    post({ type: 'node.deprecate', id: n.id, reason: '看板操作' });
    closePopup();
  };
  div.querySelector('[data-delete]').onclick = () => {
    closePopup();
    requestDeleteNode(n.id);
  };
  for (const btn of div.querySelectorAll('[data-editor-ref-remove]')) {
    btn.onclick = () => {
      post({ type: 'ref.remove', nodeId: n.id, refId: btn.dataset.editorRefRemove });
      closePopup();
    };
  }
  for (const a of div.querySelectorAll('[data-ref-url]')) {
    a.onclick = (ev) => {
      ev.preventDefault();
      post({ type: 'open.external', url: a.dataset.refUrl });
    };
  }
  state.popup = div;
}

function openEdgeEditor(edge, x, y) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup';
  const kinds = [
    { value: 'hard', label: '硬依赖（卡完结，外部上游卡开工）' },
    { value: 'mocked', label: 'Mock 并行（可开工，拆 Mock 前卡完结）' },
    { value: 'stale', label: '依赖过期（需重核，卡完结）' },
    { value: 'discovered', label: '参考关联（仅记录，不卡进度）' },
  ];
  const fromNode = findNode(edge.from);
  const toNode = findNode(edge.to);
  const dirLine = (fromNode || toNode)
    ? `<div class="edge-dir" style="font-size:12px;color:var(--rb-muted);margin:0 0 8px;">${esc((fromNode && fromNode.title) || edge.from)} → ${esc((toNode && toNode.title) || edge.to)}</div>`
    : '';
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>依赖边 <span class="badge">${esc(edge.id)}</span></h4>
    ${dirLine}
    <label>依赖类型</label><select id="ee-kind">${kinds.map((k) => `<option value="${k.value}" ${edge.kind === k.value ? 'selected' : ''}>${esc(k.label)}</option>`).join('')}</select>
    <label>备注（可选，默认留空）</label><textarea id="ee-note" placeholder="仅在有特殊约束时填写">${esc(edge.note || '')}</textarea>
    <div class="row"><button class="primary" data-save>保存</button><button class="danger" data-del>删除边</button></div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, x, y);
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-save]').onclick = () => {
    post({
      type: 'edge.update',
      id: edge.id,
      kind: div.querySelector('#ee-kind').value,
      note: div.querySelector('#ee-note').value,
    });
    closePopup();
  };
  div.querySelector('[data-del]').onclick = () => {
    post({ type: 'edge.remove', id: edge.id });
    closePopup();
  };
  state.popup = div;
}

function openAnchorMorePopup(n, rect) {
  if (state.popup && state.popup.classList.contains('anchor-more-popup') && state.popup.dataset.node === n.id) {
    closePopup();
    return;
  }
  closePopup();
  const sourceAnchors = (n.prd_refs || []).filter(isSourceAnchor);
  if (!sourceAnchors.length) {
    return;
  }
  const div = document.createElement('div');
  div.className = 'popup anchor-more-popup';
  div.dataset.node = n.id;
  const buttons = sourceAnchors.map((r) => {
    const active = r === state.selectedAnchor ? ' active' : '';
    return `<button class="node-anchor-chip${active}" data-popup-anchor="${esc(r)}" title="定位补充来源段落：@${esc(r)}">@${esc(r)}</button>`;
  }).join('');
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>补充来源锚点 (${sourceAnchors.length})</h4>
    <div class="anchor-more-list">${buttons}</div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? rect.left : window.innerWidth / 2 - 140, rect ? rect.bottom + 6 : 140);
  div.addEventListener('click', (e) => {
    if (e.target.closest('[data-close]')) {
      closePopup();
      return;
    }
    const btn = e.target.closest('[data-popup-anchor]');
    if (btn) {
      const anchor = btn.dataset.popupAnchor;
      selectAnchor(anchor, true);
      for (const item of div.querySelectorAll('[data-popup-anchor]')) {
        item.classList.toggle('active', item.dataset.popupAnchor === anchor);
      }
    }
  });
  state.popup = div;
}

function openSourceAdd(rect) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup source-add-popup';
  div.innerHTML = `<button class="close" data-close>×</button>
    <h4>添加补充来源</h4>
    <label>标题</label><input id="src-title" placeholder="如 评审会议补充口径">
    <label>可选 URL</label><input id="src-url" placeholder="http(s) 链接">
    <label>粘贴 Markdown 正文（会议纪要 / 群聊拍板）</label>
    <textarea id="src-text" placeholder="粘贴一段原文，保存为 .reqboard/sources/&lt;id&gt;.md"></textarea>
    <div class="row"><button data-cancel>取消</button><button class="primary" data-save>保存粘贴文本</button></div>
    <div class="row"><button data-pick title="输入本地文档路径或 URL 导入">从本地路径 / URL 导入</button></div>`;
  $('popup-layer').appendChild(div);
  positionPopup(div, rect ? rect.left : window.innerWidth / 2 - 170, rect ? rect.bottom + 6 : 140);
  const submit = () => {
    const titleEl = div.querySelector('#src-title');
    const textEl = div.querySelector('#src-text');
    const title = titleEl ? titleEl.value.trim() : '';
    const text = textEl ? textEl.value : '';
    if (!title) {
      showToast('请填写补充来源标题', 'error');
      if (titleEl) { titleEl.focus(); }
      return;
    }
    if (!text.trim()) {
      showToast('请粘贴会议纪要/群聊拍板，或改用「从本地路径 / URL 导入」', 'error');
      if (textEl) { textEl.focus(); }
      return;
    }
    const urlEl = div.querySelector('#src-url');
    const url = urlEl ? urlEl.value.trim() : '';
    if (url && !/^https?:\/\//i.test(url)) {
      showToast('URL 只接受 http(s) 链接', 'error');
      return;
    }
    post({
      type: 'source.add',
      title,
      kind: 'doc',
      url,
      text,
    });
    closePopup();
    showToast('正在保存补充来源…', 'info');
  };
  div.querySelector('[data-close]').onclick = closePopup;
  div.querySelector('[data-cancel]').onclick = closePopup;
  div.querySelector('[data-save]').onclick = submit;
  div.querySelector('[data-pick]').onclick = () => {
    post({ type: 'source.pick' });
    closePopup();
  };
  const textEl = div.querySelector('#src-text');
  if (textEl) {
    textEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
        e.preventDefault();
        submit();
      }
    });
  }
  state.popup = div;
}

/* ---------------- events ---------------- */

const sourceTabsEl = $('source-tabs');
if (sourceTabsEl) {
  sourceTabsEl.addEventListener('click', (e) => {
    const add = e.target.closest('[data-source-add]');
    if (add) {
      openSourceAdd(add.getBoundingClientRect());
      return;
    }
    const tab = e.target.closest('[data-source-tab]');
    if (!tab) {
      return;
    }
    state.activeSource = tab.dataset.sourceTab;
    state.selectedAnchor = null;
    renderSourceTabs();
    renderPRD();
  });
}

function openSourceRemoveConfirm(srcId, srcTitle, refCount, rect) {
  closePopup();
  const div = document.createElement('div');
  div.className = 'popup';
  div.style.left = Math.max(8, Math.min(window.innerWidth - 320, (rect && rect.left) || 24)) + 'px';
  div.style.top = Math.max(8, Math.min(window.innerHeight - 180, ((rect && rect.bottom) || 80) + 6)) + 'px';
  div.innerHTML = `<h4>删除补充来源</h4>
    <div class="why">来源「${esc(srcTitle)}」仍有 <b>${refCount}</b> 段被节点引用。物理删除后可彻底避免 Agent 再捞出过时内容（引用锚点将失效，支持 Ctrl+Z 撤销）。</div>
    <div class="popup-actions">
      <button data-cancel>取消</button>
      <button class="danger" data-confirm-remove>确认强制删除</button>
    </div>`;
  $('popup-layer').appendChild(div);
  div.querySelector('[data-cancel]').onclick = closePopup;
  div.querySelector('[data-confirm-remove]').onclick = () => {
    closePopup();
    post({ type: 'source.remove', id: srcId, force: true });
    state.activeSource = 'p';
  };
  state.popup = div;
}

function openImageLightbox(src, alt) {
  const existing = document.querySelector('.prd-lightbox');
  if (existing) {
    existing.remove();
  }
  const overlay = document.createElement('div');
  overlay.className = 'prd-lightbox';
  overlay.innerHTML = `<div class="prd-lightbox-inner"><img src="${esc(src)}" alt="${esc(alt || '')}">${alt ? `<div class="prd-lightbox-cap">${esc(alt)}</div>` : ''}</div>`;
  const close = () => {
    overlay.remove();
    document.removeEventListener('keydown', onKey);
  };
  const onKey = (ev) => {
    if (ev.key === 'Escape') {
      close();
    }
  };
  overlay.addEventListener('click', close);
  document.addEventListener('keydown', onKey);
  document.body.appendChild(overlay);
}

$('prd-list').addEventListener('click', (e) => {
  const removeSrc = e.target.closest('[data-source-remove]');
  if (removeSrc) {
    e.stopPropagation();
    const srcId = removeSrc.dataset.sourceRemove;
    const srcTitle = removeSrc.dataset.sourceTitle || srcId;
    const refCount = Number(removeSrc.dataset.refCount || 0);
    if (refCount <= 0) {
      post({ type: 'source.remove', id: srcId });
      state.activeSource = 'p';
      return;
    }
    openSourceRemoveConfirm(srcId, srcTitle, refCount, removeSrc.getBoundingClientRect());
    return;
  }
  const img = e.target.closest('img.prd-img');
  if (img) {
    e.stopPropagation();
    openImageLightbox(img.getAttribute('src') || '', img.getAttribute('alt') || '');
    return;
  }
  const link = e.target.closest('a.prd-link');
  if (link) {
    if (e.preventDefault) {
      e.preventDefault();
    }
    e.stopPropagation();
    post({ type: 'open.external', url: link.getAttribute('href') });
    return;
  }
  const block = e.target.closest('.prd-block');
  if (!block) {
    return;
  }
  const btn = e.target.closest('button[data-act]');
  if (btn) {
    e.stopPropagation();
    if (btn.dataset.act === 'create') {
      createNodeFromBlock(block.dataset.anchor, block);
    } else if (btn.dataset.act === 'attach') {
      attachAnchorToSelected(block.dataset.anchor);
    } else {
      post({
        type: 'prd.ignore',
        anchor: block.dataset.anchor,
        undo: block.dataset.cov === 'ignored',
      });
    }
    return;
  }
  commitHoverPeek();
  selectAnchor(block.dataset.anchor, true);
});

$('prd-list').addEventListener('mouseover', (e) => {
  const block = e.target.closest('.prd-block');
  if (!block || !block.dataset.anchor) {
    return;
  }
  const anchor = block.dataset.anchor;
  if (state.hoverPeek.activeKind === 'prd' && state.hoverPeek.activeId === anchor) {
    return;
  }
  const links = anchorLinksFor(anchor);
  const targets = links.canvas.length
    ? links.canvas
    : links.ext.flatMap((ext) => downstreamOfPrerequisite(ext.id).map((edge) => findNode(edge.to)).filter((x) => x && canvasNode(x.id)));
  if (!targets.length) {
    return;
  }
  const uniq = [];
  const seen = new Set();
  for (const t of targets) {
    if (!seen.has(t.id)) {
      seen.add(t.id);
      uniq.push(t);
    }
  }
  beginHoverPeek('prd', anchor, () => {
    state.hoverAnchorLinkedNodes = links.all.slice();
    applyExternalHighlight();
    return focusCanvasNodes(uniq, { exactAdaptive: true, pulse: false, animate: true });
  }, 140);
});

$('prd-list').addEventListener('mouseout', (e) => {
  const block = e.target.closest('.prd-block');
  if (!block || !block.dataset.anchor) {
    return;
  }
  if (e.relatedTarget && block.contains(e.relatedTarget)) {
    return;
  }
  const anchor = block.dataset.anchor;
  scheduleEndHoverPeek('prd', anchor, () => {
    if (state.hoverAnchorLinkedNodes.length) {
      state.hoverAnchorLinkedNodes = [];
      applyExternalHighlight();
    }
  });
});

$('anchor-links').addEventListener('click', (e) => {
  if (e.target.closest('[data-anchor-links-close]')) {
    state.anchorBarClosed = true;
    renderAnchorLinks();
    return;
  }
  const chip = e.target.closest('[data-anchor-node]');
  if (chip) {
    commitHoverPeek();
    focusAnchorNode(chip.dataset.anchorNode);
  }
});

$('dag-viewport').addEventListener('mousedown', (e) => {
  if (e.target.closest('.dag-node') || e.target.closest('[data-edge]') || e.target.closest('.dag-help') || e.button !== 0) {
    return;
  }
  commitHoverPeek();
  state.pan = { sx: e.clientX, sy: e.clientY, tx: state.view.tx, ty: state.view.ty, moved: false };
  $('dag-viewport').classList.add('panning');
});

$('dag-viewport').addEventListener('wheel', (e) => {
  e.preventDefault();
  commitHoverPeek();
  const rect = $('dag-viewport').getBoundingClientRect();
  const mx = e.clientX - rect.left;
  const my = e.clientY - rect.top;
  const factor = e.deltaY < 0 ? 1.12 : 0.89;
  const old = state.view.scale;
  const next = Math.max(0.08, Math.min(2.6, old * factor));
  state.view.tx = mx - (mx - state.view.tx) * (next / old);
  state.view.ty = my - (my - state.view.ty) * (next / old);
  state.view.scale = next;
  applyTransform();
}, { passive: false });

$('dag-viewport').addEventListener('dblclick', (e) => {
  if (e.target.closest('.dag-node') || e.target.closest('.dag-help')) {
    return;
  }
  const p = worldPoint(e.clientX, e.clientY);
  createNodeAt(p.x - NODE_W / 2, p.y - NODE_H / 2, '新功能点', []);
});

$('dag-nodes').addEventListener('mousedown', (e) => {
  const port = e.target.closest('.node-port');
  if (port) {
    const n = findNode(port.dataset.port);
    if (n) {
      const p = n.position || { x: 0, y: 0 };
      state.connect = { from: n.id, x1: p.x + NODE_W, y1: p.y + NODE_H / 2, x2: p.x + NODE_W, y2: p.y + NODE_H / 2 };
      renderSVG();
    }
    e.preventDefault();
    e.stopPropagation();
    return;
  }
  const nodeEl = e.target.closest('.dag-node');
  if (!nodeEl || e.target.closest('button') || e.target.closest('a') || e.button !== 0) {
    return;
  }
  const n = findNode(nodeEl.dataset.node);
  if (!n) {
    return;
  }
  const p = n.position || { x: 0, y: 0 };
  state.drag = { id: n.id, el: nodeEl, sx: e.clientX, sy: e.clientY, ox: p.x, oy: p.y, moved: false };
  e.preventDefault();
  e.stopPropagation();
});

$('dag-nodes').addEventListener('click', (e) => {
  const anchorChip = e.target.closest('[data-anchor-chip]');
  if (anchorChip) {
    e.stopPropagation();
    selectAnchor(anchorChip.dataset.anchorChip, true);
    return;
  }
  const anchorMore = e.target.closest('[data-anchor-more]');
  if (anchorMore) {
    e.stopPropagation();
    const n = findNode(anchorMore.dataset.anchorMore);
    if (n) {
      openAnchorMorePopup(n, anchorMore.getBoundingClientRect());
    }
    return;
  }
  const pill = e.target.closest('[data-ext-edge]');
  if (pill) {
    e.stopPropagation();
    const edge = findEdge(pill.dataset.extEdge);
    if (edge) {
      openEdgeEditor(edge, e.clientX + 6, e.clientY + 6);
    }
    return;
  }
  const approve = e.target.closest('[data-approve]');
  if (approve) {
    post({ type: 'node.approve', id: approve.dataset.approve });
    return;
  }
  const reject = e.target.closest('[data-reject]');
  if (reject) {
    post({ type: 'node.reject', id: reject.dataset.reject, reason: '看板驳回' });
    return;
  }
  const session = e.target.closest('[data-session]');
  if (session) {
    post({ type: 'open.session', sessionId: session.dataset.session });
    return;
  }
  if (justDragged) {
    return;
  }
  const nodeEl = e.target.closest('.dag-node');
  if (!nodeEl) {
    return;
  }
  const n = findNode(nodeEl.dataset.node);
  if (!n) {
    return;
  }
  selectNode(n.id, { center: false });
  closePopup();
});

$('dag-nodes').addEventListener('dblclick', (e) => {
  const nodeEl = e.target.closest('.dag-node');
  if (!nodeEl) {
    return;
  }
  e.stopPropagation();
  const n = findNode(nodeEl.dataset.node);
  if (!n) {
    return;
  }
  selectNode(n.id, { center: false });
  openNodeEditor(n, nodeEl.getBoundingClientRect());
});

$('dag-edges').addEventListener('click', (e) => {
  const hit = e.target.closest('[data-edge]');
  if (!hit) {
    return;
  }
  const edge = findEdge(hit.dataset.edge);
  if (edge) {
    openEdgeEditor(edge, e.clientX + 6, e.clientY + 6);
  }
});

window.addEventListener('mousemove', (e) => {
  if (state.drag) {
    const dx = (e.clientX - state.drag.sx) / state.view.scale;
    const dy = (e.clientY - state.drag.sy) / state.view.scale;
    const n = findNode(state.drag.id);
    if (n) {
      n.position = { x: state.drag.ox + dx, y: state.drag.oy + dy };
      state.drag.el.style.left = n.position.x + 'px';
      state.drag.el.style.top = n.position.y + 'px';
    }
    if (Math.abs(dx) > 2 || Math.abs(dy) > 2) {
      state.drag.moved = true;
    }
    renderSVG();
    return;
  }
  if (state.pan) {
    const dx = e.clientX - state.pan.sx;
    const dy = e.clientY - state.pan.sy;
    state.view.tx = state.pan.tx + dx;
    state.view.ty = state.pan.ty + dy;
    if (Math.abs(dx) > 2 || Math.abs(dy) > 2) {
      state.pan.moved = true;
    }
    applyTransform();
    return;
  }
  if (state.connect) {
    const p = worldPoint(e.clientX, e.clientY);
    state.connect.x2 = p.x;
    state.connect.y2 = p.y;
    renderSVG();
  }
});

window.addEventListener('mouseup', (e) => {
  if (state.drag) {
    const d = state.drag;
    state.drag = null;
    if (d.moved) {
      justDragged = true;
      setTimeout(() => { justDragged = false; }, 60);
      const n = findNode(d.id);
      if (n && n.position) {
        post({ type: 'node.update', id: d.id, patch: { x: n.position.x, y: n.position.y } });
      }
    }
  }
  if (state.pan) {
    const moved = state.pan.moved;
    state.pan = null;
    $('dag-viewport').classList.remove('panning');
    if (!moved) {
      clearSelection();
    }
  }
  if (state.connect) {
    const c = state.connect;
    state.connect = null;
    const el = document.elementFromPoint(e.clientX, e.clientY);
    const target = el && el.closest ? el.closest('.dag-node') : null;
    if (target && target.dataset.node && target.dataset.node !== c.from) {
      post({ type: 'edge.add', from: c.from, to: target.dataset.node, kind: 'hard' });
    } else {
      renderSVG();
    }
  }
});

/* ---------------- diff filter bar ---------------- */

$('df-exclude-tests').addEventListener('change', (e) => {
  post({ type: 'filter.update', excludeTests: !!e.target.checked });
});

if ($('df-only-mine')) {
  $('df-only-mine').addEventListener('change', (e) => {
    post({ type: 'filter.update', onlyMyCommits: !!e.target.checked });
  });
}

$('df-apply').addEventListener('click', applyDiffFilter);
$('df-reset').addEventListener('click', () => {
  post({ type: 'filter.update', reset: true });
});

for (const id of ['df-include', 'df-exclude']) {
  $(id).addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      applyDiffFilter();
    }
  });
}

$('df-search').addEventListener('input', (e) => {
  state.diffSearch = e.target.value || '';
  renderRight();
});

const diffFilterToggle = $('df-filter-toggle');
const diffAdvanced = $('df-advanced');
function syncDiffAdvanced() {
  if (diffAdvanced) {
    diffAdvanced.classList.toggle('hidden', !state.diffFilterOpen);
  }
  if (diffFilterToggle) {
    diffFilterToggle.setAttribute('aria-expanded', state.diffFilterOpen ? 'true' : 'false');
  }
}
if (diffFilterToggle) {
  diffFilterToggle.onclick = () => {
    state.diffFilterOpen = !state.diffFilterOpen;
    syncDiffAdvanced();
  };
}
syncDiffAdvanced();

const dagHelpBtn = $('dag-help-btn');
const dagHelpPopover = $('dag-help-popover');
if (dagHelpBtn && dagHelpPopover) {
  let pinned = false;
  const showHelp = (open) => dagHelpPopover.classList.toggle('hidden', !open);
  const hideUnlessPinned = () => {
    if (!pinned) {
      showHelp(false);
    }
  };
  dagHelpBtn.addEventListener('mouseenter', () => showHelp(true));
  dagHelpBtn.addEventListener('mouseleave', hideUnlessPinned);
  dagHelpBtn.addEventListener('focus', () => showHelp(true));
  dagHelpBtn.addEventListener('blur', hideUnlessPinned);
  dagHelpBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    pinned = !pinned;
    showHelp(pinned);
  });
  dagHelpPopover.addEventListener('mouseenter', () => showHelp(true));
  dagHelpPopover.addEventListener('mouseleave', hideUnlessPinned);
  document.addEventListener('click', (e) => {
    if (!e.target.closest('.dag-help')) {
      pinned = false;
      showHelp(false);
    }
  });
}

$('diff-body').addEventListener('click', (e) => {
  const refUrl = e.target.closest('[data-ref-url]');
  if (refUrl) {
    e.preventDefault();
    post({ type: 'open.external', url: refUrl.dataset.refUrl });
    return;
  }
  const refRemove = e.target.closest('[data-ref-remove]');
  if (refRemove) {
    if (!state.selectedNode) {
      return;
    }
    post({ type: 'ref.remove', nodeId: state.selectedNode, refId: refRemove.dataset.refRemove });
    return;
  }
  const jumpNodeBtn = e.target.closest('[data-jump-node]');
  if (jumpNodeBtn) {
    const target = findNode(jumpNodeBtn.dataset.jumpNode);
    if (target) {
      commitHoverPeek();
      if (canvasNode(target.id)) {
        selectNode(target.id, { center: true });
      } else if (isPrerequisiteNode(target)) {
        focusExternalNode(target);
      } else {
        selectNode(target.id, { center: false });
      }
    }
    return;
  }
  const clearStaleBtn = e.target.closest('[data-clear-stale]');
  if (clearStaleBtn) {
    post({ type: 'node.update', id: clearStaleBtn.dataset.clearStale, patch: { stale: false } });
    showToast('正在清除待复核标记…', 'info');
    return;
  }
  const unbindBtn = e.target.closest('[data-unbind-ids]');
  if (unbindBtn) {
    e.preventDefault();
    e.stopPropagation();
    const ids = String(unbindBtn.dataset.unbindIds || '').split(',').map((s) => s.trim()).filter(Boolean);
    if (ids.length) {
      post({ type: 'binding.unbind', ids });
      showToast(`正在清理 ${ids.length} 条无 Diff 历史挂载…`, 'info');
    }
    return;
  }
  const clearHoldBtn = e.target.closest('[data-clear-hold]');
  if (clearHoldBtn) {
    post({ type: 'node.update', id: clearHoldBtn.dataset.clearHold, patch: { hold: false } });
    showToast('正在解除暂停并恢复推进…', 'info');
    return;
  }
  const resetAttemptsBtn = e.target.closest('[data-reset-attempts]');
  if (resetAttemptsBtn) {
    post({ type: 'node.update', id: resetAttemptsBtn.dataset.resetAttempts, patch: { reset_attempts: true } });
    showToast('正在解除熔断并重置失败计数…', 'info');
    return;
  }
  const editNodeBtn = e.target.closest('[data-edit-node]');
  if (editNodeBtn) {
    const target = findNode(editNodeBtn.dataset.editNode);
    if (target) {
      const rect = editNodeBtn.getBoundingClientRect();
      openNodeEditor(target, { left: Math.max(8, rect.left - 340), right: rect.left - 8, top: rect.bottom + 4 });
    }
    return;
  }
  const addNodeCsBtn = e.target.closest('[data-node-constraint-add]');
  if (addNodeCsBtn) {
    openPrinciplesPopup(addNodeCsBtn.getBoundingClientRect(), {
      defaultScope: 'partial',
      defaultNodeId: addNodeCsBtn.dataset.nodeConstraintAdd,
    });
    return;
  }
  const editNodeCsBtn = e.target.closest('[data-node-constraint-edit]');
  if (editNodeCsBtn) {
    openPrinciplesPopup(editNodeCsBtn.getBoundingClientRect(), {
      defaultScope: 'partial',
      defaultNodeId: state.selectedNode || '',
      editId: editNodeCsBtn.dataset.nodeConstraintEdit,
    });
    return;
  }
  const delNodeCsBtn = e.target.closest('[data-node-constraint-del]');
  if (delNodeCsBtn) {
    const cid = delNodeCsBtn.dataset.nodeConstraintDel;
    const next = allConstraints().filter((c) => c.id !== cid);
    if (state.snap) {
      state.snap.constraints = next;
      if (state.snap.dag) {
        state.snap.dag.constraints = next;
      }
    }
    renderPrinciplesBtn();
    renderRight();
    post({ type: 'constraint.save', constraints: next });
    return;
  }
  const del = e.target.closest('[data-delete-node]');
  if (del) {
    requestDeleteNode(del.dataset.deleteNode);
    return;
  }
  const head = e.target.closest('[data-bucket]');
  if (head) {
    const key = head.dataset.bucket;
    state.bucketOpen[key] = state.bucketOpen[key] === false;
    renderRight();
    return;
  }
  const repoToggleAll = e.target.closest('[data-toggle-all-repos]');
  if (repoToggleAll) {
    e.stopPropagation();
    const targetOpen = repoToggleAll.dataset.toggleAllRepos === 'open';
    const keys = String(repoToggleAll.dataset.repoKeys || '').split('\n').filter(Boolean);
    for (const k of keys) {
      state.repoGroupOpen[k] = targetOpen;
    }
    renderRight();
    return;
  }
  const repoToggle = e.target.closest('[data-repo-toggle]');
  if (repoToggle) {
    e.stopPropagation();
    const key = repoToggle.dataset.repoToggle;
    const curOpen = state.repoGroupOpen[key] !== undefined
      ? !!state.repoGroupOpen[key]
      : repoToggle.dataset.defaultOpen === '1';
    state.repoGroupOpen[key] = !curOpen;
    renderRight();
    return;
  }
  const fileToggle = e.target.closest('[data-file-toggle]');
  if (fileToggle) {
    e.stopPropagation();
    const key = fileToggle.dataset.fileToggle;
    state.fileGroupOpen[key] = !state.fileGroupOpen[key];
    renderRight();
    return;
  }
  const helperToggle = e.target.closest('[data-helper-toggle]');
  if (helperToggle) {
    e.stopPropagation();
    const key = helperToggle.dataset.helperToggle;
    state.helperGroupOpen[key] = !state.helperGroupOpen[key];
    renderRight();
    return;
  }
  const toggleCore = e.target.closest('[data-toggle-core-only]');
  if (toggleCore) {
    state.diffCoreOnly = !state.diffCoreOnly;
    persistUiState();
    renderRight();
    return;
  }
  const startWalk = e.target.closest('[data-start-walk]');
  if (startWalk) {
    const q = state.nodeSymbolQueue || [];
    if (q.length) {
      let startIdx = q.findIndex((item) => !item.isHelper);
      if (startIdx < 0) {
        startIdx = 0;
      }
      const first = q[startIdx];
      post({
        type: 'open.diff',
        repo: first.repo,
        file: first.file,
        symbol: first.symbol,
        line: Number(first.line || 0),
        symbolQueue: q,
        queueIndex: startIdx,
      });
    }
    return;
  }
  const open = e.target.closest('[data-open-diff]');
  if (open) {
    const payload = {
      type: 'open.diff',
      repo: open.dataset.repo,
      file: open.dataset.file,
      symbol: open.dataset.symbol,
      line: Number(open.dataset.line || 0),
    };
    if (open.dataset.queueIdx !== undefined && open.dataset.queueIdx !== '' && (state.nodeSymbolQueue || []).length) {
      const idx = Number(open.dataset.queueIdx);
      if (idx >= 0 && idx < state.nodeSymbolQueue.length) {
        payload.symbolQueue = state.nodeSymbolQueue;
        payload.queueIndex = idx;
        if (!payload.symbol && state.nodeSymbolQueue[idx].symbol) {
          payload.symbol = state.nodeSymbolQueue[idx].symbol;
          payload.line = Number(state.nodeSymbolQueue[idx].line || 0);
        }
      }
    }
    post(payload);
    return;
  }
  const ref = e.target.closest('[data-prd-ref]');
  if (ref) {
    selectAnchor(ref.dataset.prdRef, true);
    return;
  }
  const pass = e.target.closest('[data-review-pass]');
  if (pass) {
    post({ type: 'node.review', id: pass.dataset.reviewPass, pass: true });
    return;
  }
  const reject = e.target.closest('[data-review-reject]');
  if (reject) {
    const box = $('reject-box');
    if (box) {
      box.classList.add('open');
      const ta = $('reject-note');
      if (ta) { ta.focus(); }
    }
    return;
  }
  const submit = e.target.closest('[data-review-submit]');
  if (submit) {
    const ta = $('reject-note');
    const note = ta ? ta.value.trim() : '';
    if (!note) {
      showToast('请填写具体批注再提交打回', 'error');
      return;
    }
    post({ type: 'node.review', id: submit.dataset.reviewSubmit, pass: false, note });
    return;
  }
  const done = e.target.closest('[data-done]');
  if (done) {
    post({ type: 'done', id: done.dataset.done });
  }
});

/* ---------------- external dock events ---------------- */

$('dock-cards').addEventListener('click', (e) => {
  const doneBtn = e.target.closest('[data-ext-done]');
  if (doneBtn) {
    e.stopPropagation();
    handlePrerequisiteDone(doneBtn.dataset.extDone);
    return;
  }
  const card = e.target.closest('.dock-card');
  if (!card) {
    return;
  }
  const id = card.dataset.extId;
  const n = findNode(id);
  commitHoverPeek();
  if (isTodoNode(n)) {
    const rect = card.getBoundingClientRect();
    selectExternal(id);
    focusExternalDownstream(id);
    openTodoEditor(n, rect);
    return;
  }
  const next = state.selectedExternal === id ? null : id;
  selectExternal(next);
  if (next) {
    focusExternalDownstream(next);
  }
});

$('dock-cards').addEventListener('mouseover', (e) => {
  const card = e.target.closest('.dock-card');
  if (!card) {
    return;
  }
  const id = card.dataset.extId;
  if (state.hoverExternal === id) {
    return;
  }
  state.hoverExternal = id;
  applyExternalHighlight();
  beginHoverPeek('dock', id, () => focusExternalDownstream(id, { exactAdaptive: true, pulse: false, animate: true }), 100);
});

$('dock-cards').addEventListener('mouseout', (e) => {
  const card = e.target.closest('.dock-card');
  if (!card) {
    return;
  }
  if (e.relatedTarget && card.contains(e.relatedTarget)) {
    return;
  }
  const id = card.dataset.extId;
  if (state.hoverExternal === id) {
    state.hoverExternal = null;
    applyExternalHighlight();
  }
  scheduleEndHoverPeek('dock', id);
});

$('btn-dock-toggle').onclick = () => {
  state.dockHidden = !state.dockHidden;
  persistDockCollapsed(state.dockHidden);
  renderDock();
};

for (const btn of document.querySelectorAll('[data-dock-filter]')) {
  btn.onclick = () => {
    state.dockFilter = btn.dataset.dockFilter;
    renderDock();
  };
}

for (const btn of document.querySelectorAll('[data-dock-type]')) {
  btn.onclick = () => {
    state.dockType = btn.dataset.dockType;
    renderDock();
  };
}

const addTodoBtn = $('btn-add-todo');
if (addTodoBtn) {
  addTodoBtn.onclick = () => openTodoAdd(addTodoBtn.getBoundingClientRect());
}

const humanInboxBtn = $('btn-human-inbox');
if (humanInboxBtn) {
  humanInboxBtn.onclick = () => {
    state.humanInboxOpen = !state.humanInboxOpen;
    renderHumanInbox();
  };
}

const humanInboxPanel = $('human-inbox-panel');
if (humanInboxPanel) {
  humanInboxPanel.addEventListener('click', (e) => {
    if (e.target.closest('[data-inbox-close]')) {
      state.humanInboxOpen = false;
      renderHumanInbox();
      return;
    }
    if (e.target.closest('[data-inbox-clear-stale]')) {
      post({ type: 'node.clear_stale', allClean: true });
      return;
    }
    const row = e.target.closest('[data-inbox-node]');
    if (!row) {
      return;
    }
    locateNode(row.dataset.inboxNode, { openRight: true });
  });
}

const dagSearchInput = $('dag-search');
const dagSearchResults = $('dag-search-results');
if (dagSearchInput && dagSearchResults) {
  dagSearchInput.addEventListener('input', (e) => {
    state.dagSearch = e.target.value || '';
    renderDagSearchResults();
  });
  dagSearchInput.addEventListener('focus', () => {
    if (state.dagSearch) {
      renderDagSearchResults();
    }
  });
  dagSearchInput.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      state.dagSearch = '';
      dagSearchInput.value = '';
      renderDagSearchResults();
      dagSearchInput.blur();
      return;
    }
    if (e.key === 'Enter') {
      const hits = searchNodes(state.dagSearch);
      if (hits.length) {
        e.preventDefault();
        locateNode(hits[0].id, { openRight: true });
        dagSearchResults.classList.add('hidden');
      }
    }
  });
  dagSearchResults.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-search-node]');
    if (!btn) {
      return;
    }
    locateNode(btn.dataset.searchNode, { openRight: true });
    dagSearchResults.classList.add('hidden');
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('.dag-search-wrap')) {
      dagSearchResults.classList.add('hidden');
    }
  });
}

const dagWarnBtn = $('btn-dag-warnings');
if (dagWarnBtn) {
  dagWarnBtn.onclick = () => {
    state.dagWarningsOpen = !state.dagWarningsOpen;
    renderDagWarnings();
  };
}

const summaryBtn = $('btn-summary');
if (summaryBtn) {
  summaryBtn.onclick = () => openSummaryPopup();
}

const principlesBtn = $('btn-principles');
if (principlesBtn) {
  principlesBtn.onclick = () => openPrinciplesPopup(principlesBtn.getBoundingClientRect());
}

const dagWarnPanel = $('dag-warnings-panel');
if (dagWarnPanel) {
  dagWarnPanel.addEventListener('click', (e) => {
    if (e.target.closest('[data-warn-close]')) {
      state.dagWarningsOpen = false;
      renderDagWarnings();
      return;
    }
    const row = e.target.closest('[data-warn-node]');
    if (!row) {
      return;
    }
    locateNode(row.dataset.warnNode, { openRight: true });
  });
}

$('btn-redline').onclick = () => {
  state.redlineOpen = !state.redlineOpen;
  renderRedline();
};

$('redline-panel').addEventListener('click', (e) => {
  if (e.target.closest('[data-redline-close]')) {
    state.redlineOpen = false;
    renderRedline();
    return;
  }
  const item = e.target.closest('[data-redline-id]');
  if (!item) {
    return;
  }
  const n = findNode(item.dataset.redlineId);
  if (!n) {
    return;
  }
  selectNode(n.id, { center: false });
  if (n.prd_refs && n.prd_refs.length) {
    selectAnchor(n.prd_refs[0], false);
  }
  for (const el of $('redline-panel').querySelectorAll('[data-redline-id]')) {
    el.classList.toggle('selected', el.dataset.redlineId === n.id);
  }
});

$('external-focus').addEventListener('click', (e) => {
  const btn = e.target.closest('[data-focus-edge]');
  if (!btn) {
    return;
  }
  const edge = findEdge(btn.dataset.focusEdge);
  if (edge) {
    openEdgeEditor(edge, e.clientX + 6, e.clientY + 6);
  }
});

$('btn-undo').onclick = () => {
  if (Number((state.snap && state.snap.undo_depth) || 0) <= 0) {
    showToast('没有可撤销的操作', 'info');
    return;
  }
  post({ type: 'undo' });
};
$('btn-redo').onclick = () => {
  if (Number((state.snap && state.snap.redo_depth) || 0) <= 0) {
    showToast('没有可重做的操作', 'info');
    return;
  }
  post({ type: 'redo' });
};

$('btn-ext-canvas').onclick = () => {
  state.showExternalCanvas = !state.showExternalCanvas;
  state.view.initialized = false;
  renderTop();
  renderDAG();
  post({ type: 'layout', includeExternal: state.showExternalCanvas });
};

$('btn-refresh').onclick = () => post({ type: 'refresh' });
$('btn-fit').onclick = () => fitView();
$('btn-layout').onclick = () => {
  state.view.initialized = false;
  post({ type: 'layout', includeExternal: state.showExternalCanvas });
};
if ($('btn-goal')) {
  $('btn-goal').onclick = () => post({ type: 'copy.goal' });
}
if ($('btn-collapse-prd')) {
  $('btn-collapse-prd').onclick = () => setPaneCollapsed('prd', true);
}
if ($('btn-expand-prd')) {
  $('btn-expand-prd').onclick = () => setPaneCollapsed('prd', false);
}
if ($('btn-collapse-diff')) {
  $('btn-collapse-diff').onclick = () => setPaneCollapsed('diff', true);
}
if ($('btn-expand-diff')) {
  $('btn-expand-diff').onclick = () => setPaneCollapsed('diff', false);
}
if ($('btn-orch')) {
  $('btn-orch').onclick = () => post({
    type: 'open.session',
    sessionId: state.snap && state.snap.orchestrator ? state.snap.orchestrator.session_id : '',
  });
}
$('btn-add-node').onclick = () => {
  const p = viewportCenterWorld();
  createNodeAt(p.x - NODE_W / 2, p.y - NODE_H / 2, '新功能点', []);
};

document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    if (state.popup) {
      closePopup();
    } else {
      clearSelection();
    }
    return;
  }
  const typing = isTypingTarget(e.target);
  if (!typing && (e.ctrlKey || e.metaKey) && !e.altKey) {
    const key = String(e.key || '').toLowerCase();
    if (key === 'z' && !e.shiftKey) {
      e.preventDefault();
      post({ type: 'undo' });
      return;
    }
    if ((key === 'z' && e.shiftKey) || key === 'y') {
      e.preventDefault();
      post({ type: 'redo' });
      return;
    }
  }
  if (!typing && !state.popup && (e.key === 'Delete' || e.key === 'Backspace') && state.selectedNode) {
    e.preventDefault();
    requestDeleteNode(state.selectedNode);
  }
});

window.addEventListener('resize', () => {
  if (state.snap) {
    applyTransform();
  }
});

window.addEventListener('message', (event) => {
  const msg = event.data;
  if (!msg || !msg.type) {
    return;
  }
  if (msg.type === 'snapshot') {
    state.snap = msg.data;
    if (state.selectedNode && !findNode(state.selectedNode)) {
      state.selectedNode = null;
    }
    if (state.selectedExternal && !findNode(state.selectedExternal)) {
      state.selectedExternal = null;
    }
    if (state.hoverExternal && !findNode(state.hoverExternal)) {
      state.hoverExternal = null;
    }
    state.anchorLinkedNodes = (state.anchorLinkedNodes || []).filter((id) => !!findNode(id));
    if (state.pendingSource) {
      if (allSources().some((s) => s.id === state.pendingSource)) {
        state.activeSource = state.pendingSource;
      }
      state.pendingSource = null;
    }
    if (state.activeSource !== 'p' && !sourceMeta(state.activeSource)) {
      state.activeSource = 'p';
    }
    render();
  } else if (msg.type === 'source.added') {
    state.pendingSource = String(msg.id || '');
  } else if (msg.type === 'focus.node') {
    const target = findNode(String(msg.id || ''));
    if (target) {
      selectNode(target.id, { center: true });
    }
  } else if (msg.type === 'toast') {
    showToast(msg.message, 'info');
  } else if (msg.type === 'error') {
    showToast(msg.message, 'error');
  }
});

function render() {
  if (!state.snap) {
    return;
  }
  applyPaneCollapse();
  syncFilterControls();
  renderTop();
  renderSourceTabs();
  renderPRD();
  renderDAG();
  renderDock();
  renderHumanInbox();
  renderDagWarnings();
  if (state.dagSearch) {
    renderDagSearchResults();
  }
  renderPrinciplesBtn();
  renderAnchorLinks();
  renderRight();
}

post({ type: 'ready' });
