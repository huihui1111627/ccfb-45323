/* 测绘院依赖求解器 · 前端（原生 JS，无构建步骤） */
'use strict';

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}
function toast(msg, ms = 2600) {
  const t = $('#toast');
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toast._timer);
  toast._timer = setTimeout(() => { t.hidden = true; }, ms);
}
async function api(path, body) {
  const opts = body ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {};
  const resp = await fetch(path, opts);
  let data = null;
  try { data = await resp.json(); } catch (e) { /* ignore */ }
  if (!resp.ok) throw new Error(data && data.error ? data.error : `HTTP ${resp.status}`);
  return data;
}

const state = {
  snapshots: [],
  repoId: 'current',
  features: [],
  examples: [],
};

/* ================= 标签页 ================= */
$$('.tab-btn').forEach(btn => btn.addEventListener('click', () => {
  $$('.tab-btn').forEach(b => b.classList.toggle('active', b === btn));
  const tab = btn.dataset.tab;
  $$('.tab-panel').forEach(p => p.classList.toggle('active', p.id === 'tab-' + tab));
  if (tab === 'browse' && !browseLoaded) loadBrowse('');
  if (tab === 'selftest') loadSelfTest();
}));

/* ================= 仓库快照 ================= */
async function loadSnapshots() {
  const data = await api('/api/snapshots');
  state.snapshots = data.snapshots || [];
  const sel = $('#repoSelect');
  sel.innerHTML = state.snapshots.map(s =>
    `<option value="${esc(s.id)}">${esc(s.label)}${s.packages ? `（${s.packages} 包）` : ''}</option>`).join('');
  const cur = state.snapshots.find(s => s.id === 'current') || state.snapshots[0];
  if (cur) {
    state.repoId = cur.id;
    sel.value = cur.id;
    $('#repoStats').textContent = cur.packages ? `${cur.packages} 包 / ${cur.versions} 版本` : '';
  }
  sel.addEventListener('change', async () => {
    state.repoId = sel.value;
    const s = state.snapshots.find(x => x.id === sel.value);
    $('#repoStats').textContent = s && s.packages ? `${s.packages} 包 / ${s.versions} 版本` : '';
    await loadFeatures();
    editors.forEach(e => e.onRepoChange && e.onRepoChange());
    if ($('#tab-browse').classList.contains('active')) loadBrowse($('#browseSearch').value);
  });
  // 对比页两个快照选择
  const oldSel = $('#diffOld'), newSel = $('#diffNew');
  oldSel.innerHTML = sel.innerHTML;
  newSel.innerHTML = sel.innerHTML;
  const v2 = state.snapshots.find(s => /v2|update|new/i.test(s.id) || /更新后|新/.test(s.label));
  oldSel.value = 'current';
  newSel.value = v2 ? v2.id : (state.snapshots.length > 1 ? state.snapshots[state.snapshots.length - 1].id : 'current');
}

async function loadFeatures() {
  try {
    const data = await api(`/api/features?repo=${encodeURIComponent(state.repoId)}`);
    state.features = data.features || [];
    editors.forEach(e => e.renderFeatures && e.renderFeatures());
  } catch (e) { /* 忽略特性加载失败 */ }
}

/* ================= 包名组合框 ================= */
function attachCombobox(input, getRepoId, onPick) {
  const box = document.createElement('div');
  box.className = 'combobox';
  input.parentNode.insertBefore(box, input);
  box.appendChild(input);
  const results = document.createElement('div');
  results.className = 'combo-results';
  results.hidden = true;
  box.appendChild(results);
  let timer = null;
  let items = [];
  let activeIdx = -1;

  async function search(q) {
    try {
      const data = await api(`/api/packages?q=${encodeURIComponent(q)}&limit=20&repo=${encodeURIComponent(getRepoId())}`);
      items = data.packages || [];
      activeIdx = items.length ? 0 : -1;
      render();
    } catch (e) { items = []; results.hidden = true; }
  }
  function render() {
    if (!items.length) { results.hidden = true; return; }
    results.innerHTML = items.map((p, i) =>
      `<div class="combo-item ${i === activeIdx ? 'active' : ''}" data-i="${i}">
         <div class="ci-name">${esc(p.name)} <span class="badge tag">${esc(p.kind || 'pkg')}</span></div>
         <div class="ci-title">${esc(p.title || '')} · ${p.version_count} 版本</div>
       </div>`).join('');
    results.hidden = false;
    $$('.combo-item', results).forEach(el => el.addEventListener('mousedown', ev => {
      ev.preventDefault();
      pick(items[Number(el.dataset.i)]);
    }));
  }
  function pick(p) {
    input.value = p.name;
    results.hidden = true;
    onPick && onPick(p);
  }
  input.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(() => search(input.value.trim()), 160);
    onPick && onPick(null, true);
  });
  input.addEventListener('focus', () => { if (input.value.trim()) search(input.value.trim()); });
  input.addEventListener('keydown', e => {
    if (results.hidden) return;
    if (e.key === 'ArrowDown') { activeIdx = Math.min(items.length - 1, activeIdx + 1); render(); e.preventDefault(); }
    else if (e.key === 'ArrowUp') { activeIdx = Math.max(0, activeIdx - 1); render(); e.preventDefault(); }
    else if (e.key === 'Enter' && activeIdx >= 0) { pick(items[activeIdx]); e.preventDefault(); }
    else if (e.key === 'Escape') { results.hidden = true; }
  });
  document.addEventListener('click', e => { if (!box.contains(e.target)) results.hidden = true; });
  return {
    setValue(v) { input.value = v || ''; },
    refresh() { if (input.value.trim()) search(input.value.trim()); },
  };
}

/* ================= 请求编辑器 ================= */
const editors = [];

function createRequestEditor(container, opts = {}) {
  const uid = 'ed' + Math.random().toString(36).slice(2, 8);
  container.innerHTML = `
    <div class="editor-section">
      <h3>📦 根包要求 <span class="muted" style="font-weight:400">（可多个，版本范围如 &gt;=1.0.0,&lt;2.0.0 / ^1.2.0 / =1.2.3 / *）</span></h3>
      <div class="roots-list"></div>
      <button class="add-row-btn" type="button" data-add-root>＋ 添加根包</button>
    </div>
    <div class="editor-section features-section">
      <h3>🧩 启用功能特性 <span class="muted" style="font-weight:400">（可选依赖仅在启用对应特性时需要）</span></h3>
      <div class="feature-grid"></div>
    </div>
    <div class="editor-section locks-section">
      <h3>🔒 锁定版本 <span class="muted" style="font-weight:400">（锁定后求解绝不改动；锁导致无解会点名该锁）</span></h3>
      <div class="locks-list"></div>
      <button class="add-row-btn" type="button" data-add-lock>＋ 添加锁定</button>
    </div>`;

  const rootsList = $('.roots-list', container);
  const locksList = $('.locks-list', container);
  const featureGrid = $('.feature-grid', container);
  const rootCombos = [];
  const lockCombos = [];

  function renderFeatures() {
    const feats = state.features;
    if (!feats.length) {
      featureGrid.innerHTML = `<div class="muted" style="grid-column:1/-1">当前仓库未声明特性目录（仍可在依赖中按特性名门控）。</div>`;
      return;
    }
    featureGrid.innerHTML = feats.map(f => `
      <label class="feature-chip" data-name="${esc(f.name)}">
        <input type="checkbox" value="${esc(f.name)}">
        <span><span class="ft-title">${esc(f.title || f.name)}</span>
          ${f.description ? `<div class="ft-desc">${esc(f.description)}</div>` : ''}</span>
      </label>`).join('');
    $$('input', featureGrid).forEach(cb => cb.addEventListener('change', () => {
      cb.closest('.feature-chip').classList.toggle('on', cb.checked);
    }));
  }

  function addRoot(prefill) {
    const row = document.createElement('div');
    row.className = 'row-card root-row';
    row.innerHTML = `
      <div class="row-top">
        <input type="text" class="pkg-name" placeholder="输入包名搜索，如 cs-cass-reader" autocomplete="off">
        <button class="icon-btn" type="button" title="删除该根包" data-del>✕</button>
      </div>
      <div class="range-line">
        <input type="text" class="pkg-range" placeholder="版本范围，默认 *" value="${esc(prefill && prefill.range ? prefill.range : '*')}">
        <select class="pkg-version" title="选择具体版本（设为精确 =）"><option value="">版本…</option></select>
      </div>`;
    rootsList.appendChild(row);
    const nameInput = $('.pkg-name', row);
    const rangeInput = $('.pkg-range', row);
    const verSelect = $('.pkg-version', row);
    const combo = attachCombobox(nameInput, () => opts.repoId ? state.repoId : state.repoId, async p => {
      if (!p) return;
      try {
        const detail = await api(`/api/package?name=${encodeURIComponent(p.name)}&repo=${encodeURIComponent(state.repoId)}`);
        verSelect.innerHTML = '<option value="">版本…</option>' +
          detail.versions.map(v => `<option value="${esc(v.version)}">${esc(v.version)}</option>`).join('');
      } catch (e) { /* ignore */ }
    });
    rootCombos.push(combo);
    verSelect.addEventListener('change', () => { if (verSelect.value) rangeInput.value = '=' + verSelect.value; });
    $('[data-del]', row).addEventListener('click', () => { row.remove(); });
    if (prefill && prefill.name) {
      nameInput.value = prefill.name;
      combo.refresh && combo.refresh();
      // 尝试填充版本下拉
      api(`/api/package?name=${encodeURIComponent(prefill.name)}&repo=${encodeURIComponent(state.repoId)}`)
        .then(detail => {
          verSelect.innerHTML = '<option value="">版本…</option>' +
            detail.versions.map(v => `<option value="${esc(v.version)}">${esc(v.version)}</option>`).join('');
        }).catch(() => {});
    }
  }

  function addLock(prefill) {
    const row = document.createElement('div');
    row.className = 'row-card lock-row';
    row.innerHTML = `
      <div class="row-top">
        <input type="text" class="lock-name" placeholder="锁定的包名" autocomplete="off">
        <input type="text" class="lock-ver" placeholder="精确版本，如 2.4.1">
        <button class="icon-btn" type="button" title="删除锁定" data-del>✕</button>
      </div>`;
    locksList.appendChild(row);
    const nameInput = $('.lock-name', row);
    const verInput = $('.lock-ver', row);
    const combo = attachCombobox(nameInput, () => state.repoId, async p => {
      if (!p) return;
      try {
        const detail = await api(`/api/package?name=${encodeURIComponent(p.name)}&repo=${encodeURIComponent(state.repoId)}`);
        verInput.setAttribute('list', 'lockver-' + uid);
        let dl = document.getElementById('lockver-' + uid);
        if (!dl) { dl = document.createElement('datalist'); dl.id = 'lockver-' + uid; document.body.appendChild(dl); }
        dl.innerHTML = detail.versions.map(v => `<option value="${esc(v.version)}">`).join('');
      } catch (e) { /* ignore */ }
    });
    lockCombos.push(combo);
    $('[data-del]', row).addEventListener('click', () => row.remove());
    if (prefill) { nameInput.value = prefill.name || ''; verInput.value = prefill.version || ''; }
  }

  $('[data-add-root]', container).addEventListener('click', () => addRoot());
  $('[data-add-lock]', container).addEventListener('click', () => addLock());

  function getValue() {
    const roots = $$('.root-row', rootsList).map(row => ({
      name: $('.pkg-name', row).value.trim(),
      range: $('.pkg-range', row).value.trim() || '*',
    })).filter(r => r.name);
    const features = $$('.feature-chip input:checked', featureGrid).map(cb => cb.value);
    const locks = {};
    $$('.lock-row', locksList).forEach(row => {
      const n = $('.lock-name', row).value.trim();
      const v = $('.lock-ver', row).value.trim();
      if (n && v) locks[n] = v;
    });
    return { roots, features, locks };
  }
  function setValue(req) {
    rootsList.innerHTML = '';
    locksList.innerHTML = '';
    (req.roots || []).forEach(r => addRoot(r));
    (req.locks ? Object.entries(req.locks) : []).forEach(([n, v]) => addLock({ name: n, version: v }));
    const set = new Set(req.features || []);
    $$('.feature-chip', featureGrid).forEach(chip => {
      const cb = $('input', chip);
      cb.checked = set.has(cb.value);
      chip.classList.toggle('on', cb.checked);
    });
  }
  function onRepoChange() {
    renderFeatures();
    // 刷新已选包的版本下拉
    $$('.root-row', rootsList).forEach(row => {
      const name = $('.pkg-name', row).value.trim();
      const sel = $('.pkg-version', row);
      if (!name) return;
      api(`/api/package?name=${encodeURIComponent(name)}&repo=${encodeURIComponent(state.repoId)}`)
        .then(d => { sel.innerHTML = '<option value="">版本…</option>' + d.versions.map(v => `<option value="${esc(v.version)}">${esc(v.version)}</option>`).join(''); })
        .catch(() => {});
    });
  }

  renderFeatures();
  addRoot({ name: 'cs-cass-reader', range: '>=1.0.0' });
  editors.push({ getValue, setValue, renderFeatures, onRepoChange });
  return { getValue, setValue };
}

/* ================= 求解结果渲染 ================= */
function roleBadge(role, capFor) {
  const map = { root: ['root', '根请求'], locked: ['locked', '🔒 锁定'], 'cap-provider': ['cap', '能力提供'], dependency: ['dep', '传递依赖'] };
  const [cls, label] = map[role] || ['tag', role];
  return `<span class="badge ${cls}">${label}${capFor ? ' · ' + esc(capFor) : ''}</span>`;
}

function renderStats(stats) {
  return `<div class="stats-row">
    <span class="stat-chip">⏱ 耗时 <b>${stats.duration_ms}</b> ms</span>
    <span class="stat-chip hot">尝试次数 <b>${stats.attempts}</b></span>
    <span class="stat-chip back">退回次数 <b>${stats.backtracks}</b></span>
    <span class="stat-chip">决策点 <b>${stats.decisions}</b></span>
    <span class="stat-chip">传播轮数 <b>${stats.propagations}</b></span>
    <span class="stat-chip">搜索节点 <b>${stats.search_nodes}</b></span>
    <span class="stat-chip">涉及包 <b>${stats.variables}</b></span>
    <span class="stat-chip">生效约束 <b>${stats.constraints}</b></span>
  </div>
  <p class="muted" style="margin:-6px 0 14px">“尝试”指求解器逐个试选版本/能力提供方的次数；“退回”指候选引发矛盾后撤销并重试的次数。</p>`;
}

function renderKeyPoints(ex) {
  if (!ex || !ex.key_points || !ex.key_points.length) return '';
  const kindLabel = { lock: '锁定', conflict: '冲突声明', root: '用户请求', dep: '依赖要求', cap: '能力', attempt: '搜索过程', info: '说明', meta: '元数据' };
  const items = ex.key_points.map((kp, i) => {
    const idx = kp.kind === 'attempt' ? '·' : (i + 1);
    const pkgs = (kp.packages || []).map(p => `<span class="pkg-chip" data-pkg="${esc(p)}">${esc(p)}</span>`).join('');
    return `<div class="keypoint">
      <div class="kp-index">${idx}</div>
      <div class="kp-body">
        <div class="kp-text"><span class="badge kind-${esc(kp.kind === 'lock' ? 'lock' : kp.kind === 'conflict' ? 'conflict' : kp.kind === 'root' ? 'root' : kp.kind === 'cap' ? 'cap' : 'dep')}">${esc(kindLabel[kp.kind] || kp.kind)}</span> ${esc(kp.text)}</div>
        ${pkgs ? `<div class="kp-pkgs">${pkgs}</div>` : ''}
      </div>
    </div>`;
  }).join('');
  let chain = '';
  if (ex.chain && ex.chain.length) {
    chain = `<div class="chain-box"><h4>依赖链（从请求到矛盾点）</h4>${ex.chain.map(l => `<div class="chain-line">${esc(l)}</div>`).join('')}</div>`;
  }
  return `<div class="explain-card">
    <h3>🧩 冲突原因：是哪几条要求凑在一起</h3>
    <div class="explain-summary">${esc(ex.summary)}</div>
    ${items}
    ${chain}
  </div>`;
}

function renderConflictTree(c) {
  if (!c) return '';
  function node(n, depth) {
    if (!n) return '';
    let reasons = '';
    (n.reasons || []).slice(0, 8).forEach(r => {
      reasons += `<div class="tree-reason">· [${esc(r.kind)}] ${esc(r.text)}</div>`;
    });
    let branches = '';
    (n.branches || []).forEach(b => {
      branches += `<div class="tree-branch">
        <div class="tree-candidate">└ 尝试 ${esc(b.candidate)}</div>
        ${node(b.conflict, depth + 1)}
      </div>`;
    });
    return `<div class="tree-node">
      <div class="tree-title">${esc(n.title)}</div>
      ${n.target ? `<div class="tree-meta">目标：${esc(n.target)}${n.lock_name ? ` · 锁定 ${esc(n.lock_name)}@${esc(n.lock_version || '')}` : ''}</div>` : ''}
      ${reasons}${branches}
    </div>`;
  }
  return `<details class="tree-details"><summary>🔎 求解过程冲突树（${(c.branches || []).length} 个分支，展开查看完整回溯）</summary>${node(c, 0)}</details>`;
}

function renderSolutionTable(sol) {
  const rows = sol.packages.map(p => `
    <tr>
      <td><span class="pkg-link" data-pkg="${esc(p.name)}">${esc(p.name)}</span></td>
      <td class="mono">${esc(p.version)}</td>
      <td>${roleBadge(p.role, p.cap_for)}</td>
    </tr>`).join('');
  return `<div class="table-wrap"><table class="data">
    <thead><tr><th>包</th><th>选中版本（每个包仅一个）</th><th>角色</th></tr></thead>
    <tbody>${rows}</tbody></table></div>`;
}

/* ---------- SVG 依赖图 ---------- */
const ROLE_COLOR = { root: '#2563eb', locked: '#b45309', 'cap-provider': '#7c3aed', dependency: '#0f766e' };

function renderGraph(container, sol) {
  const nodes = sol.packages;
  const byName = {};
  nodes.forEach(n => { byName[n.name] = n; });
  // 仅保留两端都在解中的边。
  const edges = (sol.edges || []).filter(e => byName[e.from] && byName[e.to]);

  // 分层（最长路径），处理环。
  const level = {};
  nodes.forEach(n => { level[n.name] = 0; });
  const depEdges = edges.filter(e => e.kind !== 'conflict');
  for (let iter = 0; iter < nodes.length + 2; iter++) {
    let changed = false;
    depEdges.forEach(e => {
      const lv = (level[e.from] || 0) + 1;
      if (lv > (level[e.to] || 0)) { level[e.to] = lv; changed = true; }
    });
    if (!changed) break;
  }
  const cols = {};
  nodes.forEach(n => { (cols[level[n.name]] = cols[level[n.name]] || []).push(n.name); });
  const colKeys = Object.keys(cols).map(Number).sort((a, b) => a - b);
  colKeys.forEach(k => cols[k].sort());
  const colW = 250, rowH = 62, nodeW = 214, nodeH = 46, marginX = 20, marginY = 24;
  const pos = {};
  let maxRows = 0;
  colKeys.forEach(k => {
    const arr = cols[k];
    maxRows = Math.max(maxRows, arr.length);
    arr.forEach((name, i) => {
      pos[name] = { x: marginX + k * colW, y: marginY + i * rowH };
    });
  });
  const W = marginX * 2 + (colKeys.length - 1) * colW + nodeW;
  const H = marginY * 2 + Math.max(1, maxRows) * rowH;

  const NS = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(NS, 'svg');
  svg.setAttribute('width', W); svg.setAttribute('height', H);
  svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
  svg.style.minWidth = '100%';

  const defs = document.createElementNS(NS, 'defs');
  [['arrow-dep', '#94a3b8'], ['arrow-cap', '#7c3aed'], ['arrow-conf', '#dc2626']].forEach(([id, color]) => {
    const m = document.createElementNS(NS, 'marker');
    m.setAttribute('id', id); m.setAttribute('viewBox', '0 0 10 10');
    m.setAttribute('refX', '9'); m.setAttribute('refY', '5');
    m.setAttribute('markerWidth', '7'); m.setAttribute('markerHeight', '7');
    m.setAttribute('orient', 'auto-start-reverse');
    const path = document.createElementNS(NS, 'path');
    path.setAttribute('d', 'M0,0 L10,5 L0,10 z'); path.setAttribute('fill', color);
    m.appendChild(path); defs.appendChild(m);
  });
  svg.appendChild(defs);

  function edgePath(e) {
    const a = pos[e.from], b = pos[e.to];
    if (!a || !b) return null;
    const x1 = a.x + nodeW, y1 = a.y + nodeH / 2;
    const x2 = b.x, y2 = b.y + nodeH / 2;
    const dx = Math.max(40, Math.abs(x2 - x1) * 0.5);
    return { d: `M${x1},${y1} C${x1 + dx},${y1} ${x2 - dx},${y2} ${x2},${y2}`, x1, y1, x2, y2 };
  }
  edges.forEach(e => {
    const ep = edgePath(e);
    if (!ep) return;
    const path = document.createElementNS(NS, 'path');
    let color = '#94a3b8', dash = '', marker = 'url(#arrow-dep)', width = 1.4;
    if (e.kind === 'cap-dep') { color = '#7c3aed'; dash = '6 4'; marker = 'url(#arrow-cap)'; width = 1.6; }
    if (e.kind === 'conflict') { color = '#dc2626'; dash = '4 4'; marker = 'url(#arrow-conf)'; width = 1.6; }
    path.setAttribute('d', ep.d);
    path.setAttribute('fill', 'none');
    path.setAttribute('stroke', color);
    path.setAttribute('stroke-width', width);
    if (dash) path.setAttribute('stroke-dasharray', dash);
    path.setAttribute('marker-end', marker);
    const title = document.createElementNS(NS, 'title');
    title.textContent = `${e.from}@${e.from_version} → ${e.to}@${e.to_version} [${e.kind}] ${e.range || ''}${e.capability ? ' 能力:' + e.capability : ''}${e.feature ? ' 特性:' + e.feature : ''}`;
    path.appendChild(title);
    svg.appendChild(path);
  });

  nodes.forEach(n => {
    const p = pos[n.name];
    if (!p) return;
    const g = document.createElementNS(NS, 'g');
    g.setAttribute('class', 'graph-node');
    g.setAttribute('transform', `translate(${p.x},${p.y})`);
    g.style.cursor = 'pointer';
    const color = ROLE_COLOR[n.role] || '#0f766e';
    const rect = document.createElementNS(NS, 'rect');
    rect.setAttribute('width', nodeW); rect.setAttribute('height', nodeH);
    rect.setAttribute('rx', 9);
    rect.setAttribute('fill', '#ffffff');
    rect.setAttribute('stroke', color);
    rect.setAttribute('stroke-width', 1.8);
    g.appendChild(rect);
    const bar = document.createElementNS(NS, 'rect');
    bar.setAttribute('width', 5); bar.setAttribute('height', nodeH); bar.setAttribute('rx', 2);
    bar.setAttribute('fill', color);
    g.appendChild(bar);
    const t1 = document.createElementNS(NS, 'text');
    t1.setAttribute('x', 14); t1.setAttribute('y', 18);
    t1.setAttribute('font-size', '12.5'); t1.setAttribute('font-weight', '700'); t1.setAttribute('fill', '#1f2937');
    t1.textContent = (n.role === 'locked' ? '🔒 ' : '') + (n.name.length > 26 ? n.name.slice(0, 25) + '…' : n.name);
    g.appendChild(t1);
    const t2 = document.createElementNS(NS, 'text');
    t2.setAttribute('x', 14); t2.setAttribute('y', 36);
    t2.setAttribute('font-size', '11'); t2.setAttribute('fill', color);
    t2.textContent = n.version + (n.cap_for ? '  · 提供 ' + n.cap_for : '');
    g.appendChild(t2);
    const title = document.createElementNS(NS, 'title');
    title.textContent = `${n.name}@${n.version}（${n.role}）`;
    g.appendChild(title);
    g.addEventListener('click', () => openPackage(n.name));
    svg.appendChild(g);
  });

  const card = document.createElement('div');
  card.className = 'graph-card';
  card.innerHTML = `
    <div class="graph-head">
      <h3>🕸️ 依赖关系图（${nodes.length} 个包 / ${edges.length} 条关系）</h3>
      <div class="graph-tools graph-zoom">
        <button class="btn" type="button" data-z="out">－</button>
        <button class="btn" type="button" data-z="reset">适应</button>
        <button class="btn" type="button" data-z="in">＋</button>
      </div>
    </div>
    <div class="legend">
      <span class="lg"><span class="swatch" style="background:#2563eb"></span>根请求</span>
      <span class="lg"><span class="swatch" style="background:#b45309"></span>锁定</span>
      <span class="lg"><span class="swatch" style="background:#7c3aed"></span>能力提供</span>
      <span class="lg"><span class="swatch" style="background:#0f766e"></span>传递依赖</span>
      <span class="lg"><span style="display:inline-block;width:22px;border-top:2px solid #94a3b8"></span>依赖</span>
      <span class="lg"><span style="display:inline-block;width:22px;border-top:2px dashed #7c3aed"></span>能力依赖</span>
      <span class="lg"><span style="display:inline-block;width:22px;border-top:2px dashed #dc2626"></span>冲突声明</span>
      <span class="muted">点击节点可跳转仓库浏览</span>
    </div>`;
  const scroll = document.createElement('div');
  scroll.className = 'graph-scroll';
  scroll.appendChild(svg);
  card.appendChild(scroll);
  let zoom = 1;
  $$('.graph-zoom button', card).forEach(b => b.addEventListener('click', () => {
    if (b.dataset.z === 'in') zoom = Math.min(2.2, zoom + 0.15);
    else if (b.dataset.z === 'out') zoom = Math.max(0.4, zoom - 0.15);
    else zoom = 1;
    scroll.style.zoom = zoom;
  }));
  container.appendChild(card);
}

function renderSolveResult(data) {
  const { result: res, explanation: ex } = data;
  const body = $('#resultBody');
  $('#resultEmpty').hidden = true;
  body.hidden = false;
  if (res.ok) {
    const req = res.request;
    body.innerHTML = `
      <div class="banner ok">
        <div class="b-icon">✅</div>
        <div>
          <h3>找到一组互相兼容的版本组合（${res.solution.packages.length} 个包）</h3>
          <p>所有根要求、依赖版本范围、特性门控、锁定与冲突声明均已满足；每个包仅选择一个版本。</p>
        </div>
      </div>
      ${renderStats(res.stats)}
      <h3 style="margin:4px 0 10px">📋 选中版本清单</h3>
      ${renderSolutionTable(res.solution)}
      <div id="graphMount"></div>`;
    bindPkgChips(body);
    renderGraph($('#graphMount', body), res.solution);
  } else {
    const lockBanner = ex && ex.lock_name ? `
      <div class="banner lock">
        <div class="b-icon">🔒</div>
        <div>
          <h3>无解由锁定「${esc(ex.lock_name)}@${esc(ex.lock_version || '')}」导致</h3>
          <p>该锁定是硬约束，求解过程中不会改动；请解除/放宽该锁定，或调整与之冲突的版本范围。</p>
        </div>
      </div>` : '';
    body.innerHTML = `
      <div class="banner fail">
        <div class="b-icon">❌</div>
        <div><h3>没有可行的版本组合</h3><p>求解器已完备穷举所有候选（见下方统计与冲突树），以下是可理解的矛盾原因。</p></div>
      </div>
      ${lockBanner}
      ${renderStats(res.stats)}
      ${renderKeyPoints(ex)}
      ${renderConflictTree(res.conflict)}`;
    bindPkgChips(body);
  }
}

function bindPkgChips(root) {
  $$('.pkg-chip[data-pkg], .pkg-link[data-pkg]', root).forEach(el => {
    el.addEventListener('click', () => openPackage(el.dataset.pkg));
  });
}

/* ================= 求解动作 ================= */
const solveEditor = createRequestEditor($('#solveEditor'));

async function doSolve() {
  const req = solveEditor.getValue();
  if (!req.roots.length) { showSolveError('请至少添加一个根包'); return; }
  $('#solveError').hidden = true;
  const btn = $('#solveBtn');
  btn.disabled = true;
  btn.innerHTML = '<span class="spinner"></span>求解中…';
  try {
    const data = await api('/api/solve', { repo: state.repoId, request: req });
    renderSolveResult(data);
  } catch (e) {
    showSolveError(e.message);
  } finally {
    btn.disabled = false;
    btn.textContent = '🔍 求解';
  }
}
function showSolveError(msg) {
  const el = $('#solveError');
  el.textContent = '请求失败：' + msg;
  el.hidden = false;
}
$('#solveBtn').addEventListener('click', doSolve);
$('#resetBtn').addEventListener('click', () => {
  solveEditor.setValue({ roots: [{ name: 'cs-cass-reader', range: '>=1.0.0' }], features: [], locks: {} });
  $('#resultBody').hidden = true;
  $('#resultEmpty').hidden = false;
});

/* ================= 示例 ================= */
async function loadExamples() {
  try {
    const data = await api('/api/examples');
    state.examples = data.examples || [];
    const sel = $('#exampleSelect');
    state.examples.forEach((ex, i) => {
      const o = document.createElement('option');
      o.value = String(i);
      o.textContent = ex.title;
      sel.appendChild(o);
    });
    sel.addEventListener('change', () => {
      if (sel.value === '') return;
      const ex = state.examples[Number(sel.value)];
      if (ex) {
        solveEditor.setValue(ex.request);
        toast('已载入示例：' + ex.title);
        doSolve();
      }
      sel.value = '';
    });
  } catch (e) { /* ignore */ }
}

/* ================= 仓库浏览 ================= */
let browseLoaded = false;
let browseTimer = null;

async function loadBrowse(q) {
  const list = $('#browseList');
  list.innerHTML = `<div class="loading-block"><span class="spinner"></span>加载包列表…</div>`;
  try {
    const data = await api(`/api/packages?q=${encodeURIComponent(q || '')}&limit=80&repo=${encodeURIComponent(state.repoId)}`);
    browseLoaded = true;
    if (!data.packages.length) { list.innerHTML = `<div class="empty-state">没有匹配的包</div>`; return; }
    list.innerHTML = data.packages.map(p => `
      <button class="browse-item" data-name="${esc(p.name)}">
        <div class="bi-name">${esc(p.name)} <span class="badge tag">${esc(p.kind || 'pkg')}</span></div>
        <div class="bi-title">${esc(p.title || '')}</div>
        <div class="bi-meta">${p.version_count} 个版本</div>
      </button>`).join('');
    $$('.browse-item', list).forEach(b => b.addEventListener('click', () => openPackage(b.dataset.name)));
  } catch (e) {
    list.innerHTML = `<div class="inline-error">加载失败：${esc(e.message)}</div>`;
  }
}
$('#browseSearch').addEventListener('input', e => {
  clearTimeout(browseTimer);
  browseTimer = setTimeout(() => loadBrowse(e.target.value.trim()), 200);
});

async function openPackage(name) {
  // 切到浏览页并打开详情
  $$('.tab-btn').forEach(b => b.classList.toggle('active', b.dataset.tab === 'browse'));
  $$('.tab-panel').forEach(p => p.classList.toggle('active', p.id === 'tab-browse'));
  if (!browseLoaded) await loadBrowse('');
  $$('.browse-item').forEach(b => b.classList.toggle('active', b.dataset.name === name));
  const detail = $('#browseDetail');
  detail.innerHTML = `<div class="loading-block"><span class="spinner"></span>加载 ${esc(name)} 元数据…</div>`;
  try {
    const p = await api(`/api/package?name=${encodeURIComponent(name)}&repo=${encodeURIComponent(state.repoId)}`);
    detail.innerHTML = `
      <div class="pkg-detail-header">
        <h2>${esc(p.name)} <span class="badge tag">${esc(p.kind || 'pkg')}</span></h2>
        <div class="pd-title">${esc(p.title || '')}</div>
        ${p.description ? `<div class="pd-desc">${esc(p.description)}</div>` : ''}
      </div>
      <p class="muted">共 ${p.versions.length} 个版本（新版本在前）。点击版本展开其依赖、冲突与能力声明。</p>
      <div id="versionList"></div>`;
    const vl = $('#versionList', detail);
    vl.innerHTML = p.versions.map((v, idx) => {
      const deps = (v.dependencies || []).map(d => `
        <tr>
          <td class="mono">${esc(d.name)}</td>
          <td class="mono">${esc(d.range)}</td>
          <td>${d.feature ? `<span class="badge kind-cap">特性:${esc(d.feature)}</span>` : (d.optional ? '<span class="badge tag">可选</span>' : '<span class="badge dep">必需</span>')}</td>
          <td class="muted">${esc(d.note || '')}</td>
        </tr>`).join('');
      const confs = (v.conflicts || []).map(c =>
        `<div class="conflict-line">⛔ 与 <b class="mono">${esc(c.name)} ${esc(c.range)}</b> 冲突${c.reason ? '（' + esc(c.reason) + '）' : ''}</div>`).join('');
      const provs = (v.provides || []).map(pr =>
        `<span class="provide-chip">${esc(pr.name)} @ ${esc(pr.version)}</span>`).join('');
      return `<div class="version-card ${idx === 0 ? 'open' : ''}">
        <div class="vc-head" data-toggle>
          <span class="vc-ver">${esc(v.version)}</span>
          <span class="badge tag">${idx === 0 ? '最新' : '历史'}</span>
          <span class="vc-summary">${esc(v.summary || '')}</span>
          <span class="muted">${(v.dependencies || []).length} 依赖 · ${(v.conflicts || []).length} 冲突 · ${(v.provides || []).length} 能力 ▾</span>
        </div>
        <div class="vc-body">
          ${deps ? `<div class="rel-section"><h4>依赖了谁（版本范围）</h4>
            <div class="table-wrap"><table class="dep-table"><thead><tr><th>目标包/能力</th><th>范围</th><th>门控</th><th>说明</th></tr></thead><tbody>${deps}</tbody></table></div></div>` : '<p class="muted">无依赖声明。</p>'}
          ${confs ? `<div class="rel-section"><h4>冲突声明</h4>${confs}</div>` : ''}
          ${provs ? `<div class="rel-section"><h4>提供的能力（provides）</h4>${provs}</div>` : ''}
        </div>
      </div>`;
    }).join('');
    $$('.version-card .vc-head', vl).forEach(h => h.addEventListener('click', () => h.closest('.version-card').classList.toggle('open')));
  } catch (e) {
    detail.innerHTML = `<div class="inline-error">加载包详情失败：${esc(e.message)}</div>`;
  }
}

/* ================= 版本对比 ================= */
const diffEditor = createRequestEditor($('#diffEditor'));

$('#diffBtn').addEventListener('click', runDiff);
async function runDiff() {
  const req = diffEditor.getValue();
  if (!req.roots.length) { $('#diffError').textContent = '请至少添加一个根包'; $('#diffError').hidden = false; return; }
  $('#diffError').hidden = true;
  const btn = $('#diffBtn');
  btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>对比中…';
  try {
    const data = await api('/api/diff', {
      repo_old: $('#diffOld').value, repo_new: $('#diffNew').value, request: req,
    });
    renderDiff(data);
  } catch (e) {
    const el = $('#diffError');
    el.textContent = '对比失败：' + e.message; el.hidden = false;
  } finally {
    btn.disabled = false; btn.textContent = '📊 对比两次求解结果';
  }
}

function diffPills(items, cls, fn) {
  if (!items || !items.length) return '<span class="diff-empty-line">无</span>';
  return `<div class="diff-list">${items.map(x => `<span class="diff-pill ${cls}">${fn(x)}</span>`).join('')}</div>`;
}
function renderDiff(data) {
  const d = data.diff;
  $('#diffEmpty').hidden = true;
  const body = $('#diffBody');
  body.hidden = false;
  const card = (title, ok, res, ex) => `
    <div class="diff-status-card ${ok ? 'solved' : 'failed'}">
      <h4>${esc(title)}（${esc(data.old_repo || '')} / ${esc(data.new_repo || '')}）</h4>
      <div class="ds-state">${ok ? '✅ 求解成功 · ' + res.solution.packages.length + ' 包' : '❌ 无解'}</div>
      <div class="muted">尝试 ${res.stats.attempts} · 退回 ${res.stats.backtracks} · ${res.stats.duration_ms}ms</div>
      ${!ok && ex ? `<div class="muted" style="color:#991b1b;margin-top:6px">${esc(ex.summary)}</div>` : ''}
    </div>`;
  body.innerHTML = `
    <div class="diff-status-grid">
      ${card('旧快照结果', d.old_ok, data.old.result, data.old.explanation)}
      ${card('新快照结果', d.new_ok, data.new.result, data.new.explanation)}
    </div>
    ${d.status_changed ? `<div class="banner ${d.new_ok ? 'ok' : 'fail'}"><div class="b-icon">🔄</div><div><h3>求解状态发生翻转：${d.old_status} → ${d.new_status}</h3><p>元数据更新改变了该请求的可解性。</p></div></div>`
      : (d.same ? `<div class="banner ok"><div class="b-icon">✨</div><div><h3>两次结果完全一致</h3><p>仓库更新没有改变该请求选中的版本组合。</p></div></div>`
      : `<div class="banner ok"><div class="b-icon">🔀</div><div><h3>结果发生版本变化</h3><p>状态不变，但选中的包版本有调整。</p></div></div>`)}
    <div class="diff-section"><h4>🟢 新增的包/版本（${d.added.length}）</h4>${diffPills(d.added, 'add', x => `${esc(x.name)}@${esc(x.version)}`)}</div>
    <div class="diff-section"><h4>🔴 移除的包（${d.removed.length}）</h4>${diffPills(d.removed, 'rem', x => `${esc(x.name)}@${esc(x.version)}`)}</div>
    <div class="diff-section"><h4>🟡 版本变更（${d.changed.length}）</h4>${diffPills(d.changed, 'chg', x => `${esc(x.name)}：${esc(x.from)} → ${esc(x.to)}`)}</div>
    <div class="diff-section"><h4>⚪ 版本不变（${d.unchanged.length}）</h4><div class="diff-list">${(d.unchanged || []).map(n => `<span class="diff-pill add" style="background:#f1f5f9;border-color:#cbd5e1;color:#475569">${esc(n)}</span>`).join('') || '<span class="diff-empty-line">无</span>'}</div></div>
    ${(!d.old_ok || !d.new_ok) ? `<h3>失败侧解释</h3>${renderKeyPoints(d.old_ok ? data.new.explanation : data.old.explanation)}` : ''}`;
  bindPkgChips(body);
}

/* ================= 自测报告 ================= */
async function loadSelfTest() {
  const body = $('#selftestBody');
  body.innerHTML = `<div class="loading-block"><span class="spinner"></span>读取自测报告…</div>`;
  try {
    const data = await api('/api/selftest');
    if (!data.available || (!data.summary && !data.report)) {
      body.innerHTML = `<div class="empty-state"><div class="empty-icon">🧪</div>
        <p>尚未发现自测工件。请在项目根目录运行：</p>
        <div class="code-block" style="text-align:left;display:inline-block">./scripts/selftest.sh</div>
        <p class="muted">会用固定种子生成数万包仓库、数千请求，Go 求解器双跑验证确定性，独立 Python 检查器逐条核对并做小仓库穷举。</p></div>`;
      return;
    }
    const s = data.summary || {};
    const r = data.report || { checks: [] };
    const t = s.timing_ms || {};
    const cards = [
      ['仓库包数', s.packages], ['版本节点', s.versions], ['依赖边', s.dependency_edges],
      ['安装请求', s.requests], ['可解', s.sat], ['无解', s.unsat],
      ['确定性失败', s.determinism_failures], ['埋点预期不符', s.expect_mismatches],
      ['p95 耗时(ms)', t.p95], ['最大耗时(ms)', t.max],
      ['尝试总数', s.total_attempts], ['退回总数', s.total_backtracks],
      ['小仓库穷举用例', s.small_cases], ['对比用例', s.diff_cases],
    ].map(([l, v]) => `<div class="st-card"><div class="st-label">${esc(l)}</div><div class="st-value">${v == null ? '—' : esc(String(v))}</div></div>`).join('');
    const checks = (r.checks || []).map(c => `
      <div class="check-row">
        <span class="check-icon ${c.ok ? 'pass' : 'fail'}">${c.ok ? '✓' : '✕'}</span>
        <div><b>${esc(c.name)}</b>${c.detail ? `<div class="check-detail">${esc(c.detail)}</div>` : ''}</div>
      </div>`).join('');
    body.innerHTML = `<div class="st-grid">${cards}</div>
      <div class="check-list">${checks || '<p class="muted">报告中没有检查项。</p>'}</div>`;
  } catch (e) {
    body.innerHTML = `<div class="inline-error">读取自测报告失败：${esc(e.message)}</div>`;
  }
}
$('#refreshSelfTest').addEventListener('click', loadSelfTest);

/* ================= 启动 ================= */
(async function init() {
  try {
    await loadSnapshots();
    await loadFeatures();
    await loadExamples();
  } catch (e) {
    toast('初始化失败：' + e.message, 5000);
  }
  // 深链：#browse / #diff / #selftest 切换页签；
  // #autosolve 自动求解默认请求；#example=<示例id> 载入并求解指定示例。
  const hash = location.hash || '';
  const tabMap = { '#browse': 'browse', '#diff': 'diff', '#selftest': 'selftest' };
  for (const [h, tab] of Object.entries(tabMap)) {
    if (hash.startsWith(h)) {
      $(`.tab-btn[data-tab="${tab}"]`).click();
      break;
    }
  }
  const exMatch = hash.match(/example=([\w-]+)/);
  if (exMatch) {
    const ex = state.examples.find(e => e.id === exMatch[1]);
    if (ex) {
      solveEditor.setValue(ex.request);
      try { await doSolve(); } catch (e) { /* 错误已在界面展示 */ }
    }
  } else if (hash.includes('autosolve')) {
    try { await doSolve(); } catch (e) { /* 错误已在界面展示 */ }
  }
})();
