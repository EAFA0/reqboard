// ReqBoard UI Module 5/6: right detail pane, multi-repo diff grouping & filters
'use strict';

/* ---------------- right panel ---------------- */

function groupByFile(items, statOf) {
  const map = Object.create(null);
  const list = [];
  for (const item of items) {
    const repo = item.repo || '';
    const file = item.file || '';
    const key = `${repo}:${file}`;
    if (!map[key]) {
      map[key] = { key, repo, file, added: 0, deleted: 0, items: [] };
      list.push(map[key]);
    }
    const st = statOf ? statOf(item) : { added: item.added || 0, deleted: item.deleted || 0, start: item.start || 0, kind: item.kind || '', changeKind: item.change_kind || '' };
    map[key].added += Number(st.added || 0);
    map[key].deleted += Number(st.deleted || 0);
    map[key].items.push({
      item,
      added: Number(st.added || 0),
      deleted: Number(st.deleted || 0),
      start: Number(st.start || 0),
      kind: st.kind || '',
      changeKind: st.changeKind || '',
      queueIdx: typeof st.queueIdx === 'number' ? st.queueIdx : -1,
    });
  }
  for (const g of list) {
    g.items.sort((a, b) => {
      if (a.start && b.start && a.start !== b.start) {
        return a.start - b.start;
      }
      return (b.added + b.deleted) - (a.added + a.deleted);
    });
  }
  list.sort((a, b) => (b.added + b.deleted) - (a.added + a.deleted) || a.key.localeCompare(b.key));
  return list;
}

function leafName(sym) {
  const s = String(sym || '');
  const dot = s.lastIndexOf('.');
  return dot >= 0 ? s.slice(dot + 1) : s;
}

function isHelperCandidate(entry, sharedWhy) {
  if (!entry) {
    return false;
  }
  // Explicit helper role always folds, even when it carries its own why.
  if (entry.item && entry.item.role === 'helper') {
    return true;
  }
  if (entry.changeKind !== 'added') {
    return false;
  }
  if (entry.kind !== 'func' && entry.kind !== 'method') {
    return false;
  }
  if (!/^[a-z_]/.test(leafName(entry.item && entry.item.symbol))) {
    return false;
  }
  if ((entry.added || 0) + (entry.deleted || 0) > 20) {
    return false;
  }
  // A small private function with its own distinct why records a dedicated
  // design/review decision, so keep it in the primary list. Only fold when it
  // has no why or merely broadcast the file-level shared why.
  const why = String((entry.item && entry.item.why) || '').trim();
  if (why && why !== sharedWhy) {
    return false;
  }
  return true;
}

function sharedWhyOf(items) {
  const counts = new Map();
  let best = '';
  let bestCount = 0;
  for (const entry of items) {
    const why = String((entry.item && entry.item.why) || '').trim();
    if (!why) {
      continue;
    }
    const count = (counts.get(why) || 0) + 1;
    counts.set(why, count);
    if (count > bestCount) {
      best = why;
      bestCount = count;
    }
  }
  return bestCount >= 2 ? best : '';
}

function splitPrimaryAndHelper(items, sharedWhy) {
  const primary = [];
  const helpers = [];
  for (const entry of items) {
    (isHelperCandidate(entry, sharedWhy) ? helpers : primary).push(entry);
  }
  // Never empty the main list: when every symbol looks like a small private
  // helper, keep them all as primary so Review still has an anchor.
  if (!primary.length) {
    return { primaryItems: items.slice(), helperItems: [] };
  }
  return { primaryItems: primary, helperItems: helpers };
}

function prepareFileGroup(g) {
  if (!g || g.prepared) {
    return g;
  }
  g.sharedWhy = sharedWhyOf(g.items);
  const split = splitPrimaryAndHelper(g.items, g.sharedWhy);
  g.primaryItems = split.primaryItems;
  g.helperItems = split.helperItems;
  g.prepared = true;
  for (const entry of g.items) {
    const why = String((entry.item && entry.item.why) || '').trim();
    entry.suppressWhy = !!g.sharedWhy && why === g.sharedWhy;
  }
  return g;
}

function fileGroupHTML(section, g, renderChild, opts) {
  const enhance = !!(opts && opts.enhance);
  if (enhance) {
    prepareFileGroup(g);
  }
  const toggleKey = `${section}:${g.key}`;
  const open = !!state.fileGroupOpen[toggleKey];
  const base = String(g.file || '').split('/').pop() || g.file;
  const dir = g.file.includes('/') ? g.file.slice(0, g.file.lastIndexOf('/')) : '';
  const stat = (g.added || g.deleted)
    ? `<span class="stat"><span class="add">+${g.added}</span> <span class="del">-${g.deleted}</span></span>`
    : '';
  const primaryItems = enhance ? g.primaryItems : g.items;
  const helperItems = enhance ? g.helperItems : [];
  const sharedWhy = enhance ? (g.sharedWhy || '') : '';
  const symCount = helperItems.length
    ? `<span class="fg-count">${primaryItems.length} 主干 · ${helperItems.length} 辅助</span>`
    : `<span class="fg-count">${g.items.length} 符号</span>`;
  const firstPrimary = primaryItems[0] || g.items[0];
  const firstQ = firstPrimary && typeof firstPrimary.queueIdx === 'number' && firstPrimary.queueIdx >= 0
    ? ` data-queue-idx="${firstPrimary.queueIdx}"`
    : '';
  let children = primaryItems.map(renderChild).join('');
  if (sharedWhy) {
    children = `<div class="fg-shared-why"><span class="shared-why-tag">共用说明</span><span>${esc(sharedWhy)}</span></div>` + children;
  }
  if (helperItems.length) {
    const helperKey = `${toggleKey}:helpers`;
    const helperOpen = !!state.helperGroupOpen[helperKey];
    const helperAdded = helperItems.reduce((n, e) => n + (e.added || 0), 0);
    const helperDeleted = helperItems.reduce((n, e) => n + (e.deleted || 0), 0);
    children += `<div class="fg-helper-group">
      <button class="fg-helper-toggle" data-helper-toggle="${esc(helperKey)}" title="${helperOpen ? '收起辅助函数' : '展开辅助函数'}">${helperOpen ? '▾' : '▸'} ${helperItems.length} 个辅助函数 (+${helperAdded}/-${helperDeleted})</button>
      <div class="fg-helper-list ${helperOpen ? '' : 'hidden'}">${helperItems.map(renderChild).join('')}</div>
    </div>`;
  }
  const pathLabel = (opts && opts.hideRepo)
    ? (dir ? esc(dir) : '')
    : `${esc(g.repo)}${dir ? ':' + esc(dir) : ''}`;
  return `<div class="file-group">
    <div class="file-group-head" data-open-diff data-repo="${esc(g.repo)}" data-file="${esc(g.file)}" data-symbol="" data-line="0"${firstQ} title="${esc(g.repo)}:${esc(g.file)}（点击在 IDE 打开文件；点左侧箭头展开符号）">
      <button class="fg-toggle" data-file-toggle="${esc(toggleKey)}" title="${open ? '收起符号' : '展开符号'}">${open ? '▾' : '▸'}</button>
      <span class="fg-name">${esc(base)}</span>
      ${pathLabel ? `<span class="fg-path">${pathLabel}</span>` : ''}
      ${symCount}${stat}
    </div>
    <div class="file-group-body ${open ? '' : 'hidden'}">${children}</div>
  </div>`;
}

function bucketHTML(key, title, items, renderItem) {
  const open = state.bucketOpen[key] !== false;
  let body = '<div class="empty">无</div>';
  let countLabel = `(${items.length})`;
  if (items.length) {
    if (key === 'orphan' || key === 'todelete' || key === 'other') {
      const groups = groupByFile(items);
      countLabel = `(${groups.length} 文件 · ${items.length} 符号)`;
      body = groups.map((g) => fileGroupHTML(key, g, (entry) => renderItem(entry.item))).join('');
    } else {
      body = items.map(renderItem).join('');
    }
  }
  return `<div class="bucket">
    <div class="bucket-head ${key}" data-bucket="${key}"><span>${esc(title)} ${countLabel}</span><span>${open ? '▾' : '▸'}</span></div>
    <div class="bucket-body ${open ? '' : 'hidden'}">${body}</div>
  </div>`;
}

function diffItemHTML(e) {
  const owner = (e.node_ids || []).length ? `<div class="why">node ${esc((e.node_ids || []).join(', '))}</div>` : '';
  const authors = Array.isArray(e.authors) && e.authors.length
    ? `<span class="author-chip" title="Git 提交作者">${esc(e.authors.join(', '))}</span>`
    : '';
  return `<div class="diff-item" data-open-diff data-repo="${esc(e.repo)}" data-file="${esc(e.file)}" data-symbol="${esc(e.symbol)}" data-line="${e.start || 0}" title="${esc(e.correction || '')}">
    <div class="loc">${esc(e.symbol)}${authors}<span class="stat"><span class="add">+${e.added || 0}</span> <span class="del">-${e.deleted || 0}</span></span></div>
    ${owner}
  </div>`;
}

function brokenItemHTML(b) {
  return `<div class="diff-item" data-open-diff data-repo="${esc(b.repo)}" data-file="${esc(b.file)}" data-symbol="${esc(b.symbol)}" data-line="0" title="${esc(b.correction || '')}">
    <div class="loc">${esc(b.repo)}:${esc(b.file)} :: ${esc(b.symbol)}</div>
    <div class="why">${esc(b.reason)}</div>
  </div>`;
}

function forbiddenItemHTML(f) {
  return `<div class="diff-item" data-open-diff data-repo="${esc(f.repo)}" data-file="${esc(f.file)}" data-symbol="${esc(f.symbol)}" data-line="0" title="${esc(f.correction || '')}">
    <div class="loc">[${esc(f.constraint_id)} ${esc(f.pattern)}] ${esc(f.repo)}:${esc(f.file)} :: ${esc(f.symbol)}</div>
    <div class="why">⛔ ${esc(f.rule)}${f.avoid ? '（剪枝：' + esc(f.avoid) + '）' : ''}</div>
  </div>`;
}

function parseGlobInput(value) {
  return String(value || '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

function collectAuthorNames(items) {
  const set = [];
  for (const item of items || []) {
    for (const a of (item.authors || [])) {
      if (a && !set.includes(a)) {
        set.push(a);
      }
    }
  }
  return set.sort();
}

function syncFilterControls() {
  const f = (state.snap && state.snap.filter) || {};
  const excludeTests = f.exclude_tests !== false;
  const onlyMyCommits = f.only_my_commits !== false;
  const include = Array.isArray(f.include_globs) ? f.include_globs : [];
  const ignore = Array.isArray(f.ignore_globs) ? f.ignore_globs : [];
  const toggle = $('df-exclude-tests');
  if (toggle) {
    toggle.checked = excludeTests;
  }
  const mineToggle = $('df-only-mine');
  if (mineToggle) {
    mineToggle.checked = onlyMyCommits;
    const repos = (state.snap && state.snap.check && state.snap.check.repos) || [];
    const detected = [];
    let fallback = false;
    for (const r of repos) {
      if (r && r.current_author && !detected.includes(r.current_author)) {
        detected.push(r.current_author);
      }
      if (r && r.author_fallback) {
        fallback = true;
      }
    }
    const label = mineToggle.closest ? mineToggle.closest('label') : null;
    if (label) {
      if (fallback) {
        label.title = '未检测到仓库 git user.email，已自动回退显示全部作者改动';
      } else if (detected.length) {
        label.title = `默认开启：仅将本人（${detected.join(', ')}）提交与未提交改动计入未归属告警，他人未绑定提交归入下方折叠分组`;
      }
    }
  }
  const includeInput = $('df-include');
  if (includeInput && document.activeElement !== includeInput) {
    includeInput.value = include.join(', ');
  }
  const excludeInput = $('df-exclude');
  if (excludeInput && document.activeElement !== excludeInput) {
    excludeInput.value = ignore.join(', ');
  }
  const ignored = (state.snap && state.snap.check && state.snap.check.ignored_files) || [];
  const otherAuthors = (state.snap && state.snap.check && state.snap.check.buckets && state.snap.check.buckets.other_authors) || [];
  const badge = $('df-ignored');
  if (badge) {
    const parts = [];
    const tips = [];
    if (ignored.length) {
      parts.push(`已过滤 ${ignored.length}`);
      tips.push(...ignored);
    }
    if (otherAuthors.length) {
      const names = collectAuthorNames(otherAuthors);
      parts.push(`他人 ${otherAuthors.length}`);
      tips.push(`已隐藏他人提交：${otherAuthors.length} 处${names.length ? '（' + names.join(', ') + '）' : ''}`);
    }
    badge.textContent = parts.join(' · ');
    badge.title = tips.join('\n');
  }
  const customFilter = !excludeTests || !onlyMyCommits || include.length > 0 || ignore.length > 0;
  const dot = $('df-filter-dot');
  if (dot) {
    dot.classList.toggle('hidden', !customFilter);
  }
  const toggleBtn = $('df-filter-toggle');
  if (toggleBtn) {
    toggleBtn.classList.toggle('has-active', customFilter);
    toggleBtn.title = customFilter ? '高级过滤已生效（点击展开/收起）' : '展开高级过滤';
  }
}

function applyDiffFilter() {
  const payload = {
    type: 'filter.update',
    excludeTests: !!$('df-exclude-tests').checked,
    includeGlobs: parseGlobInput($('df-include').value),
    ignoreGlobs: parseGlobInput($('df-exclude').value),
  };
  const mineToggle = $('df-only-mine');
  if (mineToggle) {
    payload.onlyMyCommits = !!mineToggle.checked;
  }
  post(payload);
}

function diffSearchTerm() {
  return String(state.diffSearch || '').trim().toLowerCase();
}

function globToRegex(pattern) {
  let re = '^';
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === '*') {
      if (pattern[i + 1] === '*') {
        if (pattern[i + 2] === '/') {
          re += '(?:.*/)?';
          i += 2;
        } else {
          re += '.*';
          i++;
        }
      } else {
        re += '[^/]*';
      }
    } else if (ch === '?') {
      re += '[^/]';
    } else if ('.+()|[]{}^$\\'.includes(ch)) {
      re += '\\' + ch;
    } else {
      re += ch;
    }
  }
  return new RegExp(re + '$');
}

function matchSingleGlob(pattern, repo, filePath) {
  const raw = String(pattern || '').trim();
  if (!raw) {
    return false;
  }
  let pat = raw;
  const colon = raw.indexOf(':');
  if (colon >= 0) {
    const wantRepo = raw.slice(0, colon);
    if (wantRepo !== '*' && wantRepo !== (repo || '')) {
      return false;
    }
    pat = raw.slice(colon + 1);
  }
  const clean = String(filePath || '').replace(/\\/g, '/').replace(/^\.\//, '');
  const target = pat.includes('/') ? clean : (clean.split('/').pop() || clean);
  try {
    return globToRegex(pat).test(target);
  } catch {
    return false;
  }
}

function changeKindMeta(ck) {
  if (ck === 'added') {
    return { cls: 'ck-added', label: '新增' };
  }
  if (ck === 'deleted') {
    return { cls: 'ck-deleted', label: '删除' };
  }
  return { cls: 'ck-modified', label: '修改' };
}

function matchesDiffSearch(item) {
  const term = diffSearchTerm();
  if (!term) {
    return true;
  }
  const hay = [
    item.repo || '',
    item.file || '',
    item.symbol || '',
    (item.node_ids || []).join(' '),
    (item.authors || []).join(' '),
  ].join(' ').toLowerCase();
  return hay.indexOf(term) >= 0;
}

function refKindLabel(kind) {
  return ({
    url: '链接',
    meeting: '会议',
    decision: '拍板',
    chat: '群聊',
  })[kind] || kind || '依据';
}

function refsSectionHTML(n) {
  const refs = (n && Array.isArray(n.refs)) ? n.refs : [];
  if (!refs.length) {
    return '';
  }
  let html = `<div class="section-title">外部依据 / 拍板摘录 (${refs.length})</div>`;
  for (const r of refs) {
    html += `<div class="ref-row" data-ref-row="${esc(r.id)}">
      <span class="ref-kind kind-${esc(r.kind)}">${esc(refKindLabel(r.kind))}</span>
      <span class="ref-title" title="${esc(r.title)}">${esc(r.title)}</span>
      ${r.url ? `<a class="ref-url" href="${esc(r.url)}" data-ref-url="${esc(r.url)}" title="${esc(r.url)}">打开链接</a>` : ''}
      <button class="ref-remove" data-ref-remove="${esc(r.id)}" title="删除该依据">×</button>
      ${r.quote ? `<div class="ref-quote">“${esc(r.quote)}”</div>` : ''}
    </div>`;
  }
  return html;
}

function renderRight() {
  const body = $('diff-body');
  const snap = state.snap;
  const buckets = (snap.check && snap.check.buckets) || {};
  const orphan = (buckets.orphan || []).filter(matchesDiffSearch);
  const otherAuthors = (buckets.other_authors || []).filter(matchesDiffSearch);
  const todelete = (buckets.to_delete || []).filter(matchesDiffSearch);
  const broken = (buckets.broken_bindings || []).filter(matchesDiffSearch);
  const forbidden = (buckets.forbidden || []).filter(matchesDiffSearch);
  const selected = findNode(state.selectedNode);
  $('sel-node-badge').textContent = selected ? selected.id : '';

  const otherAuthorNames = collectAuthorNames(otherAuthors);
  const otherTitle = otherAuthorNames.length
    ? `已隐藏他人提交（${otherAuthorNames.join(', ')}）`
    : '已隐藏他人提交';
  const globalAlertsHTML =
    (forbidden.length ? bucketHTML('broken', '禁改路径违规', forbidden, forbiddenItemHTML) : '') +
    bucketHTML('orphan', '未归属改动', orphan, diffItemHTML) +
    bucketHTML('todelete', '待清理残骸', todelete, diffItemHTML) +
    bucketHTML('broken', '失效挂载', broken, brokenItemHTML) +
    (otherAuthors.length ? bucketHTML('other', otherTitle, otherAuthors, diffItemHTML) : '');

  if (!selected) {
    body.innerHTML = globalAlertsHTML +
      '<div class="empty">在左栏点段落或在 DAG 点节点，查看该功能点的 PRD 与多仓 Diff。</div>';
    return;
  }
  const activeFilter = (snap.filter) || (snap.check && snap.check.filter) || {};
  const excludeTests = activeFilter.exclude_tests !== false;
  const includeGlobs = Array.isArray(activeFilter.include_globs) ? activeFilter.include_globs : [];
  const ignoredSet = new Set((snap.check && snap.check.ignored_files) || []);
  const isTestBinding = (b) => b.role === 'test' || /(?:_test\.go|\.test\.[jt]sx?|\.spec\.[jt]sx?|(?:^|\/)test_[^/]+\.py|_test\.py)$/i.test(String(b.file || ''));
  const attrByKey = Object.create(null);
  const attrByBindingId = Object.create(null);
  const recordDiffEntry = (e) => {
    const k = `${e.repo || ''}:${e.file || ''}::${e.symbol || ''}`;
    if (!attrByKey[k]) {
      attrByKey[k] = e;
    }
    for (const bid of (e.binding_ids || [])) {
      if (!bid) continue;
      if (!attrByBindingId[bid]) {
        attrByBindingId[bid] = {
          added: e.added || 0,
          deleted: e.deleted || 0,
          start: e.start || 0,
          kind: e.kind || '',
          change_kind: e.change_kind || '',
          untracked: !!e.untracked,
        };
      } else {
        attrByBindingId[bid].added += (e.added || 0);
        attrByBindingId[bid].deleted += (e.deleted || 0);
        if (!attrByBindingId[bid].start && e.start) {
          attrByBindingId[bid].start = e.start;
        }
      }
    }
  };
  for (const e of (buckets.attributed || [])) {
    recordDiffEntry(e);
  }
  for (const e of (buckets.to_delete || [])) {
    recordDiffEntry(e);
  }
  const hasAuditBuckets = Array.isArray(buckets.attributed) || (Array.isArray(snap.check && snap.check.repos) && snap.check.repos.length > 0);
  const lookupDiffHit = (b) => {
    if (b.id && attrByBindingId[b.id]) {
      return attrByBindingId[b.id];
    }
    return attrByKey[`${b.repo || ''}:${b.file || ''}::${b.symbol || ''}`] || null;
  };
  const allNodeBindings = (snap.bindings || []).filter((b) => b.node_id === selected.id);
  let hiddenTests = 0;
  let hiddenFiltered = 0;
  let hiddenTrivial = 0;
  const unchangedBindings = [];
  const bindings = allNodeBindings.filter((b) => {
    if (excludeTests && isTestBinding(b)) {
      hiddenTests++;
      return false;
    }
    const repoFile = `${b.repo || ''}:${b.file || ''}`;
    if (ignoredSet.has(repoFile)) {
      hiddenFiltered++;
      return false;
    }
    if (includeGlobs.length && !includeGlobs.some((g) => matchSingleGlob(g, b.repo, b.file))) {
      hiddenFiltered++;
      return false;
    }
    const hit = lookupDiffHit(b);
    if (hasAuditBuckets && !hit) {
      if (matchesDiffSearch(b)) {
        unchangedBindings.push(b);
      }
      return false;
    }
    const kind = (hit && hit.kind) || '';
    if (state.diffCoreOnly && (kind === 'const' || kind === 'var')) {
      hiddenTrivial++;
      return false;
    }
    return matchesDiffSearch(b);
  });
  const notes = selected.review_notes || [];
  const mocks = selected.self_mocks || [];
  const nodeConstraints = constraintsForNode(selected);
  const partialCsItemsHTML = nodeConstraints.map((c) => {
    const extra = [
      c.avoid ? `✘ ${esc(c.avoid)}` : '',
      (c.forbid_globs && c.forbid_globs.length) ? `⛔ ${esc(c.forbid_globs.join(', '))}` : '',
    ].filter(Boolean).join(' · ');
    return `<div class="review-note" style="display:flex;align-items:flex-start;justify-content:space-between;gap:6px">
      <div style="min-width:0;flex:1"><b>[${esc(c.id || '局部')}]</b> ✔ ${esc(c.rule)}${extra ? `<div class="why">${extra}</div>` : ''}</div>
      <span style="display:inline-flex;gap:4px;flex:0 0 auto">
        <button class="bucket-action-btn" data-node-constraint-edit="${esc(c.id || '')}" title="编辑本条局部约束">改</button>
        <button class="bucket-action-btn" data-node-constraint-del="${esc(c.id || '')}" title="移除本条局部约束">×</button>
      </span>
    </div>`;
  }).join('');
  const partialCsHTML = selected.scope === 'mine'
    ? `<div class="section-title" style="display:flex;align-items:center;justify-content:space-between"><span>本节点局部约束（路径剪枝）</span><button class="bucket-action-btn" data-node-constraint-add="${esc(selected.id)}" title="为当前节点挂载一条局部路径剪枝/禁改约束（业务拍板请挂下方 refs）">+ 挂约束</button></div>${partialCsItemsHTML || '<div class="muted" style="font-size:11px;margin-bottom:4px">无局部剪枝约束</div>'}`
    : (nodeConstraints.length ? `<div class="section-title">本节点局部约束（路径剪枝）</div>${partialCsItemsHTML}` : '');
  let html = `<div class="section-title" style="margin-top:2px;display:flex;align-items:center;justify-content:space-between"><span>功能点</span><button class="bucket-action-btn" data-edit-node="${esc(selected.id)}" title="编辑节点标题、描述、状态与标签（也可双击画布节点）">编辑</button></div>
    <div><b>${esc(selected.title)}</b> <span class="badge">${esc(selected.id)}</span></div>${partialCsHTML}
    <div class="prd-refs">${(selected.prd_refs || []).map((r) => `<span class="prd-ref" data-prd-ref="${esc(r)}">@${esc(r)}</span>`).join('') || '<span class="muted">无 PRD 锚点</span>'}</div>`;
  if (selected.description) {
    html += `<div class="why node-desc">${esc(selected.description)}</div>`;
  }
  if (selected.stale) {
    html += `<div class="stale-banner">
      <div class="stale-banner-text"><b>待复核</b>：${esc(selected.stale_reason || 'PRD 或上游发生变更')}<div class="stale-banner-note">纯调度重核标记，不阻塞完结；Agent 下轮核对完结后会自动清除。</div></div>
      <button class="bucket-action-btn" data-clear-stale="${esc(selected.id)}" title="手动清除待复核标记（支持 Undo）">清除标记</button>
    </div>`;
  }
  if (selected.hold) {
    html += `<div class="stale-banner hold-banner">
      <div class="stale-banner-text"><b>已暂停自动推进</b>：当前节点带有人工暂停锁（hold），调度器不会自动派发或认领。<div class="stale-banner-note">确认可以继续推进后点击恢复，支持撤销。</div></div>
      <button class="bucket-action-btn" data-clear-hold="${esc(selected.id)}" title="解除人工暂停锁（hold=false），恢复自动调度">恢复推进</button>
    </div>`;
  }
  const selAction = humanActions().find((a) => a.node_id === selected.id);
  if (selAction && (selAction.tags || []).some((t) => t.kind === 'circuit')) {
    html += `<div class="stale-banner circuit-banner">
      <div class="stale-banner-text"><b>连续失败已熔断</b>：${esc(selected.last_error || `已连续失败 ${selected.attempts || 0} 次`)}<div class="stale-banner-note">已移出自动调度队列；排查失败原因后可点击解除熔断并清零失败计数。</div></div>
      <button class="bucket-action-btn" data-reset-attempts="${esc(selected.id)}" title="重置失败计数（--reset-attempts），允许重新调度">解除熔断</button>
    </div>`;
  }
  const inEdges = allEdges().filter((e) => e.to === selected.id);
  const outEdges = allEdges().filter((e) => e.from === selected.id);
  if (inEdges.length || outEdges.length) {
    const rows = [];
    for (const e of inEdges) {
      const peer = findNode(e.from);
      const title = peer ? peer.title : e.from;
      const tip = e.note ? `上游依赖：${title} — ${e.note}` : `上游依赖：${title}`;
      rows.push(`<button class="node-link-btn" data-jump-node="${esc(e.from)}" title="${esc(tip)}"><span class="node-link-dir">←</span><span class="node-link-title">${esc(title)}</span>${e.kind === 'mocked' ? '<span class="node-link-kind">mock</span>' : ''}${e.note ? `<span class="node-link-note">· ${esc(e.note)}</span>` : ''}</button>`);
    }
    for (const e of outEdges) {
      const peer = findNode(e.to);
      const title = peer ? peer.title : e.to;
      const tip = e.note ? `下游影响：${title} — ${e.note}` : `下游影响：${title}`;
      rows.push(`<button class="node-link-btn" data-jump-node="${esc(e.to)}" title="${esc(tip)}"><span class="node-link-dir">→</span><span class="node-link-title">${esc(title)}</span>${e.kind === 'mocked' ? '<span class="node-link-kind">mock</span>' : ''}${e.note ? `<span class="node-link-note">· ${esc(e.note)}</span>` : ''}</button>`);
    }
    html += `<div class="section-title">上下游关联 (${inEdges.length} 入 / ${outEdges.length} 出)</div><div class="node-links-list">${rows.join('')}</div>`;
  }
  const hiddenParts = [];
  if (hiddenTests) hiddenParts.push(`${hiddenTests} 单测`);
  if (hiddenFiltered) hiddenParts.push(`${hiddenFiltered} 过滤`);
  if (hiddenTrivial) hiddenParts.push(`${hiddenTrivial} 常量/变量`);
  const hiddenHint = hiddenParts.length ? `，已隐藏 ${hiddenParts.join(' / ')}` : '';
  const statOfBinding = (b) => {
    const hit = lookupDiffHit(b);
    const added = hit ? (hit.added || 0) : 0;
    const deleted = hit ? (hit.deleted || 0) : 0;
    let changeKind = (hit && hit.change_kind) || '';
    if (!changeKind) {
      if (added > 0 && deleted === 0) changeKind = 'added';
      else if (deleted > 0 && added === 0) changeKind = 'deleted';
      else changeKind = 'modified';
    }
    return { added, deleted, start: hit ? (hit.start || 0) : 0, kind: (hit && hit.kind) || '', changeKind };
  };
  const uniqueFiles = new Set(bindings.map((b) => `${b.repo || ''}:${b.file || ''}`));
  const uniqueRepos = new Set(bindings.map((b) => b.repo || ''));
  const multiRepo = uniqueRepos.size >= 2;
  const symbolQueue = [];
  const registerGroupInQueue = (g) => {
    prepareFileGroup(g);
    const ordered = [...g.primaryItems, ...g.helperItems];
    for (const entry of ordered) {
      entry.queueIdx = symbolQueue.length;
      symbolQueue.push({
        repo: entry.item.repo || '',
        file: entry.item.file || '',
        symbol: entry.item.symbol || '',
        line: entry.start || 0,
        kind: entry.kind || '',
        changeKind: entry.changeKind || 'modified',
        added: entry.added || 0,
        deleted: entry.deleted || 0,
        why: entry.item.why || '',
        role: entry.item.role || '',
        isHelper: g.helperItems.includes(entry),
        sharedWhy: g.sharedWhy || '',
      });
    }
  };

  const addedBindings = [];
  const adaptedBindings = [];
  let addedGroups = [];
  let adaptedGroups = [];
  let allGroups = [];
  let repoBuckets = [];

  if (multiRepo) {
    const byRepo = new Map();
    for (const b of bindings) {
      const repoName = b.repo || '(default)';
      if (!byRepo.has(repoName)) {
        byRepo.set(repoName, { repo: repoName, bindings: [], addedBindings: [], adaptedBindings: [], added: 0, deleted: 0 });
      }
      const rb = byRepo.get(repoName);
      rb.bindings.push(b);
      const st = statOfBinding(b);
      rb.added += st.added;
      rb.deleted += st.deleted;
      if (st.changeKind === 'added') {
        rb.addedBindings.push(b);
      } else {
        rb.adaptedBindings.push(b);
      }
    }
    repoBuckets = Array.from(byRepo.values()).map((rb) => {
      rb.addedGroups = groupByFile(rb.addedBindings, statOfBinding);
      rb.adaptedGroups = groupByFile(rb.adaptedBindings, statOfBinding);
      rb.allGroups = [...rb.addedGroups, ...rb.adaptedGroups];
      rb.fileCount = new Set(rb.bindings.map((b) => b.file || '')).size;
      return rb;
    });
    repoBuckets.sort((a, b) => {
      const aHasAdd = a.addedBindings.length > 0 ? 0 : 1;
      const bHasAdd = b.addedBindings.length > 0 ? 0 : 1;
      if (aHasAdd !== bHasAdd) return aHasAdd - bHasAdd;
      const aDiff = a.added + a.deleted;
      const bDiff = b.added + b.deleted;
      if (aDiff !== bDiff) return bDiff - aDiff;
      if (a.bindings.length !== b.bindings.length) return b.bindings.length - a.bindings.length;
      return a.repo.localeCompare(b.repo);
    });
    for (const rb of repoBuckets) {
      for (const g of rb.allGroups) {
        registerGroupInQueue(g);
      }
    }
  } else {
    for (const b of bindings) {
      if (statOfBinding(b).changeKind === 'added') {
        addedBindings.push(b);
      } else {
        adaptedBindings.push(b);
      }
    }
    addedGroups = groupByFile(addedBindings, statOfBinding);
    adaptedGroups = groupByFile(adaptedBindings, statOfBinding);
    allGroups = [...addedGroups, ...adaptedGroups];
    for (const g of allGroups) {
      registerGroupInQueue(g);
    }
  }
  state.nodeSymbolQueue = symbolQueue;

  const isRepoOpen = (rb, idx) => {
    const k = `${selected.id}:${rb.repo}`;
    if (state.repoGroupOpen[k] !== undefined) {
      return !!state.repoGroupOpen[k];
    }
    return repoBuckets.length <= 3 || idx < 2;
  };
  const repoToggleAllBtn = multiRepo
    ? (() => {
        const anyClosed = repoBuckets.some((rb, idx) => !isRepoOpen(rb, idx));
        return anyClosed
          ? `<button class="bucket-action-btn" data-toggle-all-repos="open" data-repo-keys="${esc(repoBuckets.map((rb) => `${selected.id}:${rb.repo}`).join('\n'))}" title="展开本节点涉及的全部仓库">展开全部仓</button>`
          : `<button class="bucket-action-btn" data-toggle-all-repos="close" data-repo-keys="${esc(repoBuckets.map((rb) => `${selected.id}:${rb.repo}`).join('\n'))}" title="折叠本节点涉及的全部仓库">折叠多仓</button>`;
      })()
    : '';
  const countText = bindings.length
    ? `${multiRepo ? `${repoBuckets.length} 仓 · ` : ''}${uniqueFiles.size} 文件 · ${bindings.length} 符号${hiddenHint}`
    : `0${hiddenHint}`;
  if (selected.summary) {
    html += `<div class="node-summary-card"><div class="node-summary-title">改动导读</div><div class="node-summary-body">${esc(selected.summary)}</div></div>`;
  }
  const walkBtn = symbolQueue.length
    ? `<button class="bucket-action-btn" data-start-walk title="按「新增骨架 → 存量适配」顺序逐个符号在 IDE 中打开定位">按符号连看 ▶</button>`
    : '';
  html += `<div class="section-title diff-section-head">
    <span>本节点改动 (${countText})</span>
    <span class="diff-section-tools">
      ${repoToggleAllBtn}
      <button class="bucket-action-btn ${state.diffCoreOnly ? 'active-pill' : ''}" data-toggle-core-only title="隐藏 const/var 碎块，优先聚焦 type/func/method 骨架">仅看函数/类型</button>
      ${walkBtn}
    </span>
  </div>`;
  const renderBindingItem = ({ item: b, added, deleted, start, kind, changeKind, queueIdx, suppressWhy }) => {
    const stat = (added || deleted)
      ? `<span class="stat"><span class="add">+${added}</span> <span class="del">-${deleted}</span></span>`
      : '';
    const ck = changeKindMeta(changeKind);
    const kindBadge = kind && kind !== 'file' ? `<span class="kind-chip">${esc(kind)}</span>` : '';
    const qAttr = queueIdx >= 0 ? ` data-queue-idx="${queueIdx}"` : '';
    return `<div class="binding" data-open-diff data-repo="${esc(b.repo)}" data-file="${esc(b.file)}" data-symbol="${esc(b.symbol)}" data-line="${start}"${qAttr}>
      <div class="loc"><span class="ck-chip ${ck.cls}">${ck.label}</span>${esc(b.symbol)}${kindBadge}${stat}<span class="role-chip role-${esc(b.role)}">${esc(b.role)}</span></div>
      ${b.why && !suppressWhy ? `<div class="why">${esc(b.why)}</div>` : ''}
    </div>`;
  };
  const renderSplitGroups = (prefix, aGroups, aCount, mGroups, mCount, groupOpts) => {
    let out = '';
    if (aGroups.length && mGroups.length) {
      out += `<div class="diff-group-label group-added">新增符号 · 先看骨架（${aGroups.length} 文件 · ${aCount} 符号）</div>`;
      for (const g of aGroups) {
        out += fileGroupHTML(`${prefix}:add`, g, renderBindingItem, groupOpts);
      }
      out += `<div class="diff-group-label group-adapted">存量修改 / 删除 · 再看适配（${mGroups.length} 文件 · ${mCount} 符号）</div>`;
      for (const g of mGroups) {
        out += fileGroupHTML(`${prefix}:mod`, g, renderBindingItem, groupOpts);
      }
    } else {
      for (const g of [...aGroups, ...mGroups]) {
        out += fileGroupHTML(prefix, g, renderBindingItem, groupOpts);
      }
    }
    return out;
  };
  if (!bindings.length) {
    html += '<div class="empty">当前筛选条件下无可展示的本节点挂载改动；未归属改动会进下方全局「未归属改动」。</div>';
  } else if (multiRepo) {
    for (let i = 0; i < repoBuckets.length; i++) {
      const rb = repoBuckets[i];
      const rKey = `${selected.id}:${rb.repo}`;
      const open = isRepoOpen(rb, i);
      const rStat = (rb.added || rb.deleted)
        ? `<span class="stat"><span class="add">+${rb.added}</span> <span class="del">-${rb.deleted}</span></span>`
        : '';
      const rBody = renderSplitGroups(
        `node:${selected.id}:${rb.repo}`,
        rb.addedGroups,
        rb.addedBindings.length,
        rb.adaptedGroups,
        rb.adaptedBindings.length,
        { enhance: true, hideRepo: true }
      );
      html += `<div class="repo-group">
        <div class="repo-group-head" data-repo-toggle="${esc(rKey)}" data-default-open="${open ? '1' : '0'}" title="点击展开或折叠该仓库的改动">
          <span class="rg-arrow">${open ? '▾' : '▸'}</span>
          <span class="rg-name">${esc(rb.repo)}</span>
          <span class="rg-meta">${rb.fileCount} 文件 · ${rb.bindings.length} 符号</span>
          ${rStat}
        </div>
        <div class="repo-group-body ${open ? '' : 'hidden'}">${rBody}</div>
      </div>`;
    }
  } else {
    html += renderSplitGroups(`node:${selected.id}`, addedGroups, addedBindings.length, adaptedGroups, adaptedBindings.length, { enhance: true });
  }
  if (unchangedBindings.length) {
    const uIds = unchangedBindings.map((b) => b.id).filter(Boolean);
    const cleanBtn = uIds.length
      ? `<button class="bucket-action-btn" data-unbind-ids="${esc(uIds.join(','))}" title="移除这些相对 base 已无 git 改动的历史挂载（不改业务代码，Ctrl+Z 可一步撤销）">清理无 Diff 挂载</button>`
      : '';
    const uRows = unchangedBindings.map((b) => `<div class="unchanged-row" data-open-diff data-repo="${esc(b.repo)}" data-file="${esc(b.file)}" data-symbol="${esc(b.symbol)}" data-line="0">
      <div class="loc"><span class="muted">${esc(b.repo)}:${esc(b.file)}</span> :: <b>${esc(b.symbol || '(file)')}</b></div>
      ${b.why ? `<div class="why">${esc(b.why)}</div>` : ''}
    </div>`).join('');
    html += `<details class="unchanged-bindings-box">
      <summary><span>已无 Diff 的历史挂载 (${unchangedBindings.length} 符号 · 已合入基线或未改动，不计入本次变动)</span>${cleanBtn}</summary>
      <div class="unchanged-bindings-list">${uRows}</div>
    </details>`;
  }
  if (mocks.length) {
    html += '<div class="section-title">Mock 债</div>';
    for (const m of mocks) {
      html += `<div class="review-note ${m.resolved ? 'resolved' : ''}">${esc(m.id)} · ${m.resolved ? '已销账' : '未销账'}：${esc(m.desc)}</div>`;
    }
  }
  if (notes.length) {
    html += '<div class="section-title">Review 批注</div>';
    for (const r of notes) {
      const refChip = r.prd_ref
        ? ` <span class="prd-ref" data-prd-ref="${esc(r.prd_ref)}" title="点击定位对应 PRD 原文">@${esc(r.prd_ref)}</span>`
        : '';
      const targetChip = r.target ? ` <span class="badge">${esc(r.target)}</span>` : '';
      html += `<div class="review-note ${r.status === 'resolved' ? 'resolved' : ''}">${esc(r.id)} · ${esc(r.status)}${refChip}${targetChip}：${esc(r.comment)}</div>`;
    }
  }
  const hasOpenNotes = notes.some((r) => r.status === 'open');
  html += refsSectionHTML(selected);
  html += `<div class="review-actions">
    <button data-review-reject="${esc(selected.id)}" title="发现不符合需求范围的改动时打回，让 Agent 下轮修复">标问题让 Agent 修</button>
    ${hasOpenNotes ? `<button data-review-pass="${esc(selected.id)}" title="关闭当前节点的未解决批注">关闭批注</button>` : ''}
    <button data-done="${esc(selected.id)}" title="执行 4 道客观门禁并标记完结">标记完结</button>
    <button class="danger" data-delete-node="${esc(selected.id)}" title="删除节点（有 bindings 时需确认）">删除</button>
  </div>
  <div class="reject-box" id="reject-box">
    <textarea id="reject-note" placeholder="说明越界或偏差点，Agent 下轮会自动修复并关闭批注"></textarea>
    <button class="primary" data-review-submit="${esc(selected.id)}">提交打回</button>
  </div>
  <div class="section-title">全局改动告警（全仓）</div>
  ${globalAlertsHTML}`;
  body.innerHTML = html;
}

