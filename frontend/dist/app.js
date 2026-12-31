import { esc, renderInlineMd, renderMarkdown } from './markdown.js';
import { renderDiffView as renderDiffViewMod } from './diff.js';
import {
  termState,
  initTerminal,
  decodeBase64Bytes,
  updateTermRoleButtons,
  setTermStatus,
  showTermEmptyState,
  openTerminalTab,
  openEmbeddedTerminal,
} from './terminal.js';

const COLUMNS = [
  { id: 'triage', label: 'Triage' },
  { id: 'todo', label: 'Todo' },
  { id: 'ready', label: 'Ready' },
  { id: 'running', label: 'Running' },
  { id: 'blocked', label: 'Blocked' },
  { id: 'waiting', label: 'Waiting on Others' },
  { id: 'review', label: 'Review' },
  { id: 'done', label: 'Done' },
  { id: 'failed', label: 'Failed' },
  { id: 'ignored', label: 'Ignored' },
];

// Columns that stay collapsed by default and never auto-expand on new/dropped cards.
const ALWAYS_STAY_COLLAPSED = new Set(['ignored']);

const TOOL_PRESETS = [
  { label: 'Git Read', value: 'Bash(git status *),Bash(git diff *),Bash(git log *),Bash(git branch *),Bash(git remote *)' },
  { label: 'Git Commit', value: 'Bash(git add *),Bash(git commit *)' },
  { label: 'Go Test', value: 'Bash(go test *),Bash(go vet *)' },
  { label: 'Elixir Mix', value: 'Bash(mix test *),Bash(mix compile *)' },
  { label: 'Terraform Plan', value: 'Bash(terraform fmt *),Bash(terraform validate *),Bash(terraform plan *)' },
  { label: 'GH Read-Only', value: 'Bash(gh pr view *),Bash(gh issue view *),Bash(gh pr list *),Bash(gh issue list *)' },
  { label: 'AWS Read-Only', value: 'Bash(aws ssm get-parameter *),Bash(aws ssm describe-parameters *),Bash(aws sts get-caller-identity *)' },
];

const state = {
  filterProject: '',
  filterPriority: 0,
  searchQuery: '',
  needsMeOnly: false,
  starredOnly: false,
  hideDone: false,
  diffMode: 'split', // 'split' | 'unified'
  lastDiffText: '',
  selectedDiffFile: 0,
  projects: [],
  tasks: [],
  events: [],
  engine: {},
  unmergedCommits: {},
  currentTaskId: null,
  currentTaskStatus: null,
  currentTaskTitle: '',
  editingRepoSlug: null,
  selectedTasks: new Set(),
  templates: [],
  collapsedCols: new Set(['ignored']),
  expandedEmptyCols: new Set(),
  prevColCounts: {},
};

let discoverCfg = {
  workspace_dirs: [],
  docs_dirs: [],
  include_github: true,
  include_claude_md: true,
  prompt: '',
  default_status: 'triage',
  schedule_mode: 'off',
  schedule_quick_gh: true,
  last_run_at: 0,
};

function api() {
  return window.go?.main?.App;
}

function toast(msg, kind = 'info') {
  const container = document.getElementById('toast-container');
  const el = document.createElement('div');
  el.className = `toast ${kind}`;
  el.textContent = msg;
  container.appendChild(el);
  setTimeout(() => el.remove(), 3500);
}


function fmtFullDateTime(unixSec) {
  if (!unixSec) return '';
  return new Date(unixSec * 1000).toLocaleString();
}

function fmtDateTime(unixSec) {
  if (!unixSec) return '';
  return new Date(unixSec * 1000).toLocaleString([], {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
}

function fmtTime(unixSec, nowMs = Date.now()) {
  if (!unixSec) return '';
  const d = new Date(unixSec * 1000);
  const diffSec = Math.floor((nowMs - d.getTime()) / 1000);
  if (diffSec < 0) {
    return diffSec > -60 ? 'just now' : fmtDateTime(unixSec);
  }
  if (diffSec < 10) return 'just now';
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  if (diffSec < 2 * 86400) return `${Math.floor(diffSec / 86400)}d ago`;
  return fmtDateTime(unixSec);
}

function fmtTimeHtml(unixSec, className = '') {
  if (!unixSec) return '';
  const cls = className ? ` class="${esc(className)}"` : '';
  return `<span${cls} data-ts="${Number(unixSec)}" title="${esc(fmtFullDateTime(unixSec))}">${esc(fmtTime(unixSec))}</span>`;
}

function refreshRelativeTimes() {
  const nowMs = Date.now();
  document.querySelectorAll('[data-ts]').forEach((el) => {
    const ts = Number(el.dataset.ts);
    if (!ts) return;
    const next = fmtTime(ts, nowMs);
    if (el.textContent !== next) el.textContent = next;
  });
}


// --- Human-Readable Event Formatting ---
function formatEventSummary(ev) {
  let obj = {};
  try { obj = JSON.parse(ev.payload_json || '{}'); } catch {}

  const kindLabel = {
    created: 'Created',
    triage_decision: 'Manager',
    claimed: 'Claimed',
    updated: 'Updated',
    promoted: 'Promoted',
    blocked: 'Blocked',
    unblocked: 'Unblocked',
    completed: 'Completed',
    gave_up: 'Gave up',
  }[ev.kind] || ev.kind;

  let text = '';
  switch (ev.kind) {
    case 'created':
      text = `Created in ${obj.project_slug || 'repo'}${obj.status ? ` as ${obj.status}` : ''}${obj.priority ? ` (P${obj.priority})` : ''}`;
      if (obj.title) text += `: ${obj.title}`;
      break;
    case 'claimed':
      text = `Worker started attempt #${obj.attempt || 1}${obj.project ? ` on ${obj.project}` : ''}`;
      break;
    case 'promoted':
      text = `Unblocked and moved to ready${obj.parent_id ? ` (parent ${obj.parent_id} completed)` : ''}`;
      break;
    case 'blocked':
      text = obj.reason || 'Waiting for user input';
      break;
    case 'unblocked':
      text = `Moved ${obj.from_status || 'blocked'} → ${obj.to_status || 'ready'}`;
      if (obj.reply) text += `: "${obj.reply}"`;
      break;
    case 'completed':
      text = obj.summary || `Marked done${obj.from_status ? ` (from ${obj.from_status})` : ''}`;
      break;
    case 'gave_up':
      text = `Stopped after ${obj.attempts || '?'} attempts: ${obj.reason || 'unknown error'}`;
      break;
    case 'triage_decision':
      text = obj.reason || obj.decision || 'Manager evaluated board';
      break;
    case 'updated':
      if (obj.from_status && obj.to_status && obj.from_status !== obj.to_status) {
        text = `Moved ${obj.from_status} → ${obj.to_status}`;
      } else {
        text = obj.note || 'Updated card fields';
      }
      if (obj.note && text !== obj.note) text += ` (${obj.note})`;
      if (obj.summary) text += ` — ${obj.summary}`;
      break;
    default:
      text = obj.reason || obj.summary || obj.note || '';
      if (!text) {
        text = Object.entries(obj).map(([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : v}`).join(' · ');
      }
  }
  return { kindLabel, text: text || 'No additional details' };
}

function renderEventCard(ev) {
  const { kindLabel, text } = formatEventSummary(ev);
  const el = document.createElement('div');
  el.className = 'event-item';
  el.innerHTML = `
    <div>
      <span class="event-kind">${esc(kindLabel)}</span>
      ${ev.task_id ? `<a class="mono rel-link" data-open-task="${esc(ev.task_id)}">${esc(ev.task_id)}</a>` : ''}
      ${fmtTimeHtml(ev.created_at, 'event-time')}
    </div>
    <div class="event-summary">${esc(stripAnsi(text))}</div>
    <details class="event-raw-details">
      <summary>Raw payload</summary>
      <pre>${esc(stripAnsi(ev.payload_json))}</pre>
    </details>
  `;
  const link = el.querySelector('[data-open-task]');
  if (link) {
    link.onclick = (e) => {
      e.preventDefault();
      openTaskModal(link.dataset.openTask);
    };
  }
  return el;
}

function renderDiffView() { return renderDiffViewMod(state); }


// --- Board Refresh & Render ---
async function refresh() {
  if (!api()) return;
  try {
    const snap = await api().GetBoard(state.filterProject);
    state.projects = snap.projects || [];
    state.tasks = snap.tasks || [];
    state.events = snap.events || [];
    state.engine = snap.engine || {};
    state.unmergedCommits = snap.unmerged_commits || {};
    renderTopbar();
    renderPills();
    renderBoard();
    renderActivity();
    syncOpenTaskModal();
  } catch (err) {
    toast(`Refresh failed: ${err}`, 'error');
  }
}

function renderTopbar() {
  const badge = document.getElementById('engine-badge');
  const stats = document.getElementById('worker-stats');
  const btnPause = document.getElementById('btn-pause');

  const paused = !!state.engine.paused;
  badge.textContent = paused ? 'Paused' : 'Engine Active';
  badge.className = `status-pill ${paused ? 'paused' : 'running'}`;
  btnPause.textContent = paused ? 'Resume' : 'Pause';

  const active = state.engine.active_workers || 0;
  const max = state.engine.max_workers || 3;
  stats.textContent = `${active} / ${max} workers`;
}

function appendToolPreset(inputEl, presetVal) {
  const existing = (inputEl.value || '').split(',').map(s => s.trim()).filter(Boolean);
  const toAdd = presetVal.split(',').map(s => s.trim()).filter(Boolean);
  for (const item of toAdd) {
    if (!existing.includes(item)) existing.push(item);
  }
  inputEl.value = existing.join(',');
}

function renderToolPresets(containerId, inputId) {
  const container = document.getElementById(containerId);
  if (!container) return;
  container.innerHTML = '';
  const input = document.getElementById(inputId);
  for (const preset of TOOL_PRESETS) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'preset-chip';
    btn.textContent = `+ ${preset.label}`;
    btn.title = preset.value;
    btn.onclick = () => appendToolPreset(input, preset.value);
    container.appendChild(btn);
  }
}

function extractURLs(text) {
  if (!text) return [];
  const matches = String(text).match(/https?:\/\/[^\s)>\]]+/g) || [];
  const seen = new Set();
  const out = [];
  for (const m of matches) {
    const clean = m.replace(/[.,;:'"]+$/, '');
    if (!seen.has(clean)) {
      seen.add(clean);
      out.push(clean);
    }
  }
  return out;
}

function classifyGitHubURL(url) {
  try {
    const u = new URL(url);
    const parts = u.pathname.split('/').filter(Boolean);
    if (u.hostname === 'github.com' && parts.length >= 4) {
      if (parts[2] === 'pull') return { kind: 'pr', label: `PR #${parts[3]}`, title: `${parts[0]}/${parts[1]}#${parts[3]} — ${url}` };
      if (parts[2] === 'issues') return { kind: 'issue', label: `Issue #${parts[3]}`, title: `${parts[0]}/${parts[1]}#${parts[3]} — ${url}` };
    }
    return { kind: 'link', label: u.hostname + (parts.length ? '/' + parts[parts.length - 1] : ''), title: url };
  } catch {
    return { kind: 'link', label: url, title: url };
  }
}

function shortURLLabel(url) {
  return classifyGitHubURL(url).label;
}

function renderPills() {
  const select = document.getElementById('repo-select');
  const editBtn = document.getElementById('btn-edit-selected-repo');
  const bar = document.getElementById('project-pills');

  // Count open tasks per project
  const openCounts = {};
  for (const t of state.tasks) {
    if (t.status !== 'done') {
      openCounts[t.project_slug] = (openCounts[t.project_slug] || 0) + 1;
    }
  }

  // Always keep dropdown synced (best UX when >6 repos)
  select.innerHTML = `<option value="">All Repos (${state.projects.length})</option>` +
    state.projects.map(p => {
      const cnt = openCounts[p.slug] || 0;
      const off = p.active ? '' : ' [off]';
      return `<option value="${esc(p.slug)}">${esc(p.name)}${off}${cnt ? ` (${cnt})` : ''}</option>`;
    }).join('');
  select.value = state.filterProject;
  editBtn.classList.toggle('hidden', !state.filterProject);

  // Show inline quick pills only when repo count is compact (<= 6)
  bar.innerHTML = '';
  if (state.projects.length > 6) {
    bar.classList.add('hidden');
    return;
  }
  bar.classList.remove('hidden');

  const allPill = document.createElement('button');
  allPill.className = `pill ${state.filterProject === '' ? 'active' : ''}`;
  allPill.textContent = 'All Repos';
  allPill.onclick = () => {
    state.filterProject = '';
    saveUIPrefs();
    refresh();
  };
  bar.appendChild(allPill);

  for (const p of state.projects) {
    const btn = document.createElement('button');
    btn.className = `pill ${state.filterProject === p.slug ? 'active' : ''}`;
    btn.innerHTML = `<span>${esc(p.name)}</span>${p.active ? '' : '<span class="meta-text">(off)</span>'} <span class="pill-gear" title="Edit repo">&#9881;</span>`;
    btn.onclick = (e) => {
      if (e.target.classList.contains('pill-gear')) {
        openRepoModal(p);
        return;
      }
      state.filterProject = p.slug;
      saveUIPrefs();
      refresh();
    };
    bar.appendChild(btn);
  }
}

function renderBoard() {
  const board = document.getElementById('board');
  board.innerHTML = '';

  const q = state.searchQuery.trim().toLowerCase();
  const visibleTasks = state.tasks.filter(t => {
    if (state.filterPriority > 0 && t.priority !== state.filterPriority) return false;
    if (state.needsMeOnly && t.status !== 'blocked' && t.status !== 'review') return false;
    if (state.starredOnly && !t.starred) return false;
    if (q) {
      const hay = `${t.id} ${t.title} ${t.project_slug} ${t.body || ''} ${t.blocked_reason || ''}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });

  const cols = COLUMNS.filter(c => {
    if (state.hideDone && c.id === 'done') return false;
    if (state.needsMeOnly && c.id !== 'blocked' && c.id !== 'review') return false;
    return true;
  });

  const byId = {};
  const childrenByParent = {};
  for (const t of state.tasks) {
    byId[t.id] = t;
    if (t.parent_id) {
      if (!childrenByParent[t.parent_id]) childrenByParent[t.parent_id] = [];
      childrenByParent[t.parent_id].push(t);
    }
  }

  const byStatus = {};
  for (const col of cols) byStatus[col.id] = [];
  for (const t of visibleTasks) {
    if (byStatus[t.status]) byStatus[t.status].push(t);
  }

  for (const col of cols) {
    const items = byStatus[col.id].sort((a, b) => (b.starred ? 1 : 0) - (a.starred ? 1 : 0));
    const count = items.length;
    const prevCount = state.prevColCounts[col.id] ?? count;

    // Auto-uncollapse whenever a card moves into this column (unless sticky-collapsed like 'ignored').
    if (!ALWAYS_STAY_COLLAPSED.has(col.id) && count > 0 && prevCount === 0) {
      state.collapsedCols.delete(col.id);
    }
    state.prevColCounts[col.id] = count;

    // Auto-collapse empty columns unless the user manually expanded them.
    // Sticky-collapsed columns stay collapsed even when non-empty until manually clicked.
    const isCollapsed = state.collapsedCols.has(col.id) || (count === 0 && !state.expandedEmptyCols.has(col.id));

    const colEl = document.createElement('div');
    colEl.dataset.status = col.id;

    const handleDrop = async (e) => {
      e.preventDefault();
      colEl.classList.remove('drag-over');
      const innerBody = colEl.querySelector('.column-body');
      if (innerBody) innerBody.classList.remove('drag-over');
      const taskId = e.dataTransfer.getData('text/plain');
      const fromStatus = e.dataTransfer.getData('application/x-kabanx-status');
      const toStatus = col.id;
      if (!taskId || fromStatus === toStatus) return;

      if (toStatus === 'blocked') {
        toast('Moving to Blocked requires a reason — enter one below.', 'info');
        await openTaskModal(taskId);
        document.getElementById('td-status').value = 'blocked';
        return;
      }

      try {
        await api().UpdateTask(taskId, { status: toStatus });
        // Expand destination column on drop unless it is sticky-collapsed ('ignored').
        if (!ALWAYS_STAY_COLLAPSED.has(toStatus)) {
          state.collapsedCols.delete(toStatus);
        }
        toast(`Moved ${taskId} → ${toStatus}`, 'ok');
        refresh();
      } catch (err) {
        toast(`Move failed: ${err}`, 'error');
      }
    };

    if (isCollapsed) {
      colEl.className = 'column collapsed';
      colEl.title = `Click to expand ${col.label} (${count})`;
      colEl.innerHTML = `
        <span class="column-collapsed-count">${count}</span>
        <span class="column-collapsed-label">${col.label}</span>
      `;
      colEl.onclick = () => {
        state.collapsedCols.delete(col.id);
        if (count === 0) state.expandedEmptyCols.add(col.id);
        saveUIPrefs();
        renderBoard();
      };
      colEl.addEventListener('dragover', (e) => {
        e.preventDefault();
        e.dataTransfer.dropEffect = 'move';
        colEl.classList.add('drag-over');
      });
      colEl.addEventListener('dragleave', (e) => {
        if (!colEl.contains(e.relatedTarget)) colEl.classList.remove('drag-over');
      });
      colEl.addEventListener('drop', handleDrop);
      board.appendChild(colEl);
      continue;
    }

    colEl.className = 'column';
    colEl.innerHTML = `
      <div class="column-header">
        <span>${col.label}</span>
        <div style="display:flex;align-items:center;gap:6px;">
          <span class="col-count">${count}</span>
          <button class="col-collapse-btn" type="button" title="Collapse ${col.label}">&laquo;</button>
        </div>
      </div>
      <div class="column-body"></div>
    `;
    colEl.querySelector('.col-collapse-btn').onclick = (e) => {
      e.stopPropagation();
      state.collapsedCols.add(col.id);
      state.expandedEmptyCols.delete(col.id);
      saveUIPrefs();
      renderBoard();
    };
    const body = colEl.querySelector('.column-body');
    body.dataset.status = col.id;

    // Column drop target
    body.addEventListener('dragover', (e) => {
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      body.classList.add('drag-over');
    });
    body.addEventListener('dragleave', (e) => {
      if (!body.contains(e.relatedTarget)) {
        body.classList.remove('drag-over');
      }
    });
    body.addEventListener('drop', handleDrop);

    for (const t of items) {
      const card = document.createElement('div');
      card.className = `card status-${t.status}${t.starred ? ' is-starred' : ''}`;
      card.draggable = true;
      card.dataset.taskId = t.id;
      const isPerm = isPermissionBlocked(t);
      const isCheckout = isCheckoutBlocked(t);
      const blockedLabel = isPerm ? '<strong>Permission needed:</strong> ' : isCheckout ? '<strong>Checkout needed:</strong> ' : '';
      const blockedHtml = t.status === 'blocked' && t.blocked_reason
        ? `<div class="card-blocked-note${(isPerm || isCheckout) ? ' is-perm' : ''}">${blockedLabel}${esc(stripAnsi(t.blocked_reason))}</div>`
        : '';
      const parentTitle = t.parent_id && byId[t.parent_id] ? byId[t.parent_id].title : '';
      const parentHtml = t.parent_id
        ? `<span title="Subtask of ${esc(parentTitle || t.parent_id)}">&#8627; ${esc(t.parent_id)}</span>`
        : '';
      const kids = childrenByParent[t.id] || [];
      const kidsDone = kids.filter(k => k.status === 'done').length;
      const kidsHtml = kids.length > 0 ? `<span class="child-progress">${kidsDone}/${kids.length} done</span>` : '';
      let ghURLs = extractURLs([t.pr_url || '', t.title || '', t.body || '', t.summary || '', t.blocked_reason || ''].join('\n'))
        .filter(u => {
          const k = classifyGitHubURL(u).kind;
          return k === 'pr' || k === 'issue';
        });
      // Child cards often only mention "#74" while the full URL lives on their parent card.
      if (t.parent_id && byId[t.parent_id]) {
        const p = byId[t.parent_id];
        const parentGH = extractURLs([p.pr_url || '', p.title || '', p.body || '', p.summary || '', p.blocked_reason || ''].join('\n'))
          .filter(u => {
            const k = classifyGitHubURL(u).kind;
            return k === 'pr' || k === 'issue';
          });
        const seen = new Set(ghURLs);
        for (const u of parentGH) {
          if (!seen.has(u)) {
            seen.add(u);
            ghURLs.push(u);
          }
        }
      }
      ghURLs = ghURLs.slice(0, 4);
      const unmerged = state.unmergedCommits[t.id] || 0;
      const agentBadgeHtml = t.agent_provider
        ? `<span class="card-agent-chip" title="Agent override: ${esc(t.agent_provider)}${t.agent_effort ? ` (${esc(t.agent_effort)})` : ''}">${esc(t.agent_provider)}${t.agent_effort ? `·${esc(t.agent_effort)}` : ''}</span>`
        : '';
      const chipParts = ghURLs.map(u => {
        const info = classifyGitHubURL(u);
        return `<button type="button" class="card-link-chip ${info.kind}" data-open-url="${esc(u)}" title="${esc(info.title)}">&#8599; ${esc(info.label)}</button>`;
      });
      if (unmerged > 0) {
        chipParts.push(`<span class="card-link-chip unmerged" title="${unmerged} commit(s) ahead of base branch (not merged)">&#9679; ${unmerged} unmerged</span>`);
      }
      const cardLinksHtml = chipParts.length > 0
        ? `<div class="card-links">${chipParts.join('')}</div>`
        : '';
      card.innerHTML = `
        <div class="card-top">
          <div style="display:flex;align-items:center;gap:4px;">
            <input type="checkbox" class="card-select-cb" data-select-task="${esc(t.id)}" ${state.selectedTasks.has(t.id) ? 'checked' : ''} title="Select for bulk action" />
            <span class="project-badge">${esc(t.project_slug)}</span>
          </div>
          <div class="card-top-right">
            <button type="button" class="star-btn${t.starred ? ' starred' : ''}" data-star-task="${esc(t.id)}" title="${t.starred ? 'Unstar card' : 'Star card'}" aria-label="${t.starred ? 'Unstar card' : 'Star card'}" aria-pressed="${t.starred ? 'true' : 'false'}">${t.starred ? '&#9733;' : '&#9734;'}</button>
            <span class="prio-badge prio-${t.priority}">P${t.priority}</span>
          </div>
        </div>
        <div class="card-title">${esc(t.title)}</div>
        ${blockedHtml}
        ${cardLinksHtml}
        <div class="card-footer">
          <span class="mono">${esc(t.id)}</span>
          ${agentBadgeHtml}
          ${kidsHtml}
          ${parentHtml}
          <span>${t.attempts > 0 ? `${t.attempts}/${t.max_attempts}` : ''}</span>
        </div>
      `;
      card.querySelectorAll('[data-star-task]').forEach(btn => {
        btn.onclick = (e) => {
          e.stopPropagation();
          toggleTaskStar(t.id, !t.starred);
        };
      });
      card.querySelectorAll('[data-select-task]').forEach(cb => {
        cb.onclick = (e) => {
          e.stopPropagation();
          if (cb.checked) state.selectedTasks.add(t.id);
          else state.selectedTasks.delete(t.id);
          updateBulkBar();
        };
      });
      card.querySelectorAll('[data-open-url]').forEach(chip => {
        chip.onclick = (e) => {
          e.stopPropagation();
          api().OpenURL(chip.dataset.openUrl);
        };
      });
      let dragged = false;
      card.addEventListener('dragstart', (e) => {
        dragged = true;
        card.classList.add('dragging');
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData('text/plain', t.id);
        e.dataTransfer.setData('application/x-kabanx-status', t.status);
      });
      card.addEventListener('dragend', () => {
        card.classList.remove('dragging');
        document.querySelectorAll('.column-body.drag-over').forEach(el => el.classList.remove('drag-over'));
        setTimeout(() => { dragged = false; }, 0);
      });
      card.onclick = () => {
        if (!dragged) openTaskModal(t.id);
      };
      body.appendChild(card);
    }

    board.appendChild(colEl);
  }
}

function renderActivity() {
  const list = document.getElementById('activity-list');
  list.innerHTML = '';
  for (const ev of state.events) {
    list.appendChild(renderEventCard(ev));
  }
}

// --- Markdown Field Toggle Helper ---
function setMdFieldMode(field, editing) {
  const rendered = document.getElementById(`td-${field}-rendered`);
  const input = document.getElementById(`td-${field}`);
  const btn = document.getElementById(`btn-toggle-${field}-edit`);
  if (editing) {
    rendered.classList.add('hidden');
    input.classList.remove('hidden');
    btn.textContent = 'Preview';
  } else {
    const val = input.value;
    if (val && val.trim()) {
      rendered.innerHTML = renderMarkdown(val);
      rendered.classList.remove('empty');
    } else {
      rendered.textContent = field === 'body' ? 'No description.' : 'No summary yet.';
      rendered.classList.add('empty');
    }
    rendered.classList.remove('hidden');
    input.classList.add('hidden');
    btn.textContent = 'Edit';
  }
}

function isTaskModalOpen() {
  const modal = document.getElementById('task-modal');
  return !!(state.currentTaskId && modal && !modal.classList.contains('hidden'));
}

function stripAnsi(s) {
  if (!s) return '';
  return String(s)
    .replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, '')
    .replace(/\x1b[P_^X][^\x07\x1b]*(?:\x07|\x1b\\)/g, '')
    .replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, '')
    .replace(/\x1b[()*+./-][0-9A-Za-z]/g, '')
    .replace(/\x1b[@-Z\\-_78=>cDMEHMNZ]/g, '')
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g, '');
}

function isPermissionBlocked(t) {
  if (!t || t.status !== 'blocked') return false;
  if (t.requested_tools && t.requested_tools.trim()) return true;
  const reason = stripAnsi(t.blocked_reason || '').toLowerCase();
  return reason.startsWith('permission needed') || reason.includes('approve the requested tool permission');
}

function syncStarBtn(el, starred) {
  if (!el) return;
  el.classList.toggle('starred', !!starred);
  el.innerHTML = starred ? '&#9733;' : '&#9734;';
  const label = starred ? 'Unstar card' : 'Star card';
  el.title = label;
  el.setAttribute('aria-label', label);
  el.setAttribute('aria-pressed', starred ? 'true' : 'false');
}

async function toggleTaskStar(taskId, nextStarred) {
  const t = state.tasks.find(x => x.id === taskId);
  const prev = t ? !!t.starred : !nextStarred;
  if (t) t.starred = !!nextStarred;
  if (state.currentTaskId === taskId) {
    syncStarBtn(document.getElementById('td-star-btn'), !!nextStarred);
  }
  renderBoard();
  try {
    await api().UpdateTask(taskId, { starred: !!nextStarred });
  } catch (err) {
    if (t) t.starred = prev;
    if (state.currentTaskId === taskId) {
      syncStarBtn(document.getElementById('td-star-btn'), prev);
    }
    renderBoard();
    toast(`Failed to update star: ${err}`, 'error');
  }
}

function isCheckoutBlocked(t) {
  if (!t || t.status !== 'blocked') return false;
  const reason = stripAnsi(t.blocked_reason || '').toLowerCase();
  return reason.includes('not checked out locally');
}
function syncTaskModalStatusUI(t, { resetReply = false } = {}) {
  state.currentTaskStatus = t.status;
  document.getElementById('td-status-badge').textContent = t.status;
  document.getElementById('td-status').value = t.status;
  syncStarBtn(document.getElementById('td-star-btn'), !!t.starred);

  document.getElementById('btn-approve-done').classList.toggle('hidden', t.status !== 'review' && t.status !== 'blocked' && t.status !== 'waiting');
  const resetAttBtn = document.getElementById('btn-reset-attempts');
  if (resetAttBtn) {
    const showReset = t.attempts > 0 && (t.attempts >= t.max_attempts || t.status === 'blocked' || t.status === 'failed');
    resetAttBtn.classList.toggle('hidden', !showReset);
  }
  document.getElementById('btn-move-waiting').classList.toggle('hidden', t.status !== 'blocked' && t.status !== 'triage');
  document.getElementById('btn-ignore-task').classList.toggle('hidden', t.status === 'ignored' || t.status === 'done');
  document.getElementById('btn-stop-worker').classList.toggle('hidden', t.status !== 'running');

  const banner = document.getElementById('td-blocked-banner');
  const bannerTitle = document.getElementById('td-blocked-title');
  const permBox = document.getElementById('td-perm-box');
  const permInput = document.getElementById('td-perm-input');
  const checkoutBox = document.getElementById('td-checkout-box');
  const checkoutUrlInput = document.getElementById('td-checkout-url');
  const checkoutPathInput = document.getElementById('td-checkout-path');
  if (t.status === 'blocked') {
    banner.classList.remove('hidden');
    const hasPerm = isPermissionBlocked(t);
    const needsCheckout = isCheckoutBlocked(t);
    banner.classList.toggle('is-perm', hasPerm || needsCheckout);
    bannerTitle.textContent = hasPerm
      ? 'Permission Requested — Approval Needed'
      : needsCheckout
        ? 'Repository Not Checked Out Locally'
        : 'Blocked — Waiting for Your Input';
    if (hasPerm) {
      permBox.classList.remove('hidden');
      if (resetReply || document.activeElement !== permInput) {
        permInput.value = t.requested_tools || '';
      }
    } else {
      permBox.classList.add('hidden');
      permInput.value = '';
    }
    if (checkoutBox) {
      if (needsCheckout) {
        checkoutBox.classList.remove('hidden');
        const proj = state.projects.find(p => p.slug === t.project_slug);
        if ((resetReply || !checkoutPathInput.value) && document.activeElement !== checkoutPathInput) {
          checkoutPathInput.value = proj?.repo_path || '';
        }
        if ((resetReply || !checkoutUrlInput.value) && document.activeElement !== checkoutUrlInput) {
          api().SuggestProjectRepoURL(t.id).then(suggested => {
            if (suggested && state.currentTaskId === t.id && document.activeElement !== checkoutUrlInput && !checkoutUrlInput.value) {
              checkoutUrlInput.value = suggested;
            }
          }).catch(() => {});
        }
      } else {
        checkoutBox.classList.add('hidden');
        checkoutUrlInput.value = '';
        checkoutPathInput.value = '';
      }
    }
    document.getElementById('td-blocked-reason').innerHTML = renderMarkdown(stripAnsi(t.blocked_reason || 'Waiting for user input.'));
    if (resetReply) {
      document.getElementById('td-reply-input').value = '';
    }
  } else {
    banner.classList.add('hidden');
    banner.classList.remove('is-perm');
    permBox.classList.add('hidden');
    if (checkoutBox) {
      checkoutBox.classList.add('hidden');
      checkoutUrlInput.value = '';
      checkoutPathInput.value = '';
    }
  }

  const telemetryParts = [];
  if (t.total_tokens) telemetryParts.push(`<span>Tokens: ${t.total_tokens.toLocaleString()}</span>`);
  if (t.cost_usd) telemetryParts.push(`<span>Cost: $${t.cost_usd.toFixed(4)}</span>`);
  if (t.duration_sec) telemetryParts.push(`<span>Runtime: ${t.duration_sec}s</span>`);
  document.getElementById('td-meta-bar').innerHTML = `
    <span>Attempts: ${t.attempts}/${t.max_attempts}</span>
    ${telemetryParts.join('')}
    ${t.branch ? `<span>Branch: ${esc(t.branch)}</span>` : ''}
    ${t.worktree_path ? `<span>Worktree: ${esc(t.worktree_path)}</span>` : ''}
  `;
}

async function syncOpenTaskModal() {
  if (!isTaskModalOpen()) return;
  const taskId = state.currentTaskId;
  let t = state.tasks.find(x => x.id === taskId);
  if (!t) {
    try {
      const d = await api().GetTaskDetail(taskId);
      if (!isTaskModalOpen() || state.currentTaskId !== taskId) return;
      t = d?.task;
    } catch {
      return;
    }
  }
  if (!t) return;
  const statusChanged = t.status !== state.currentTaskStatus;
  syncTaskModalStatusUI(t, { resetReply: false });
  if (statusChanged) {
    try {
      const d = await api().GetTaskDetail(taskId);
      if (!isTaskModalOpen() || state.currentTaskId !== taskId) return;
      const evList = document.getElementById('td-events-list');
      evList.innerHTML = '';
      for (const ev of (d.events || [])) {
        evList.appendChild(renderEventCard(ev));
      }
      const msgList = document.getElementById('td-messages');
      msgList.innerHTML = '';
      for (const m of (d.messages || [])) {
        const mEl = document.createElement('div');
        mEl.className = `msg-item ${String(m.author || '').replace(/[^a-z0-9_-]/gi, '').toLowerCase() || 'user'}`;
        mEl.innerHTML = `
          <div class="msg-meta"><strong>${esc(m.author)}</strong> · ${fmtTimeHtml(m.created_at)}</div>
          <div class="msg-body md-view" style="border:none;background:transparent;padding:0;">${renderMarkdown(stripAnsi(m.body))}</div>
        `;
        msgList.appendChild(mEl);
      }
      if (document.getElementById('td-summary').classList.contains('hidden')) {
        document.getElementById('td-summary').value = d.task.summary || '';
        setMdFieldMode('summary', false);
      }
      document.getElementById('td-branch-info').textContent = d.task.branch ? `${d.task.branch} → ${d.project.base_branch}` : 'No worktree branch yet';
    } catch {
      // Status UI is already synced from the board snapshot.
    }
  }
}

// --- Task Detail Modal ---
async function loadCardAgentSelectors(task) {
  const provSel = document.getElementById('td-agent-provider');
  const effortWrap = document.getElementById('td-agent-effort-wrap');
  const effortSel = document.getElementById('td-agent-effort');
  if (!provSel || !effortWrap || !effortSel) return;

  try {
    const [providers, aiCfg] = await Promise.all([
      api().ListAIProviders(),
      api().GetAIConfig(),
    ]);
    settingsState.providers = providers || [];
    const defaultID = (aiCfg && aiCfg.worker_provider) || 'claude';
    const disabledSet = new Set(((aiCfg && aiCfg.disabled_providers) || []).map(x => String(x).toLowerCase()));
    const currentProv = (task.agent_provider || '').toLowerCase();
    const currentEffort = (task.agent_effort || '').toLowerCase();

    const byID = new Map(settingsState.providers.map(p => [p.id, p]));
    const defInfo = byID.get(defaultID);
    const defLabel = defInfo ? defInfo.name : defaultID;

    const opts = [`<option value="">Default (${esc(defLabel)})</option>`];
    for (const p of settingsState.providers) {
      const enabled = !disabledSet.has(p.id);
      if (p.found && enabled) {
        opts.push(`<option value="${esc(p.id)}">${esc(p.name)}</option>`);
      } else if (p.id === currentProv) {
        const reason = !p.found ? 'not installed' : 'disabled';
        opts.push(`<option value="${esc(p.id)}">${esc(p.name)} (${reason})</option>`);
      }
    }
    provSel.innerHTML = opts.join('');
    provSel.value = currentProv;

    const syncEffort = (provValue, effortValue) => {
      const effID = provValue || defaultID;
      const info = byID.get(effID);
      if (info && info.supports_effort && Array.isArray(info.effort_levels) && info.effort_levels.length > 0) {
        const eOpts = ['<option value="">Default</option>'];
        for (const lvl of info.effort_levels) {
          eOpts.push(`<option value="${esc(lvl)}">${esc(lvl.charAt(0).toUpperCase() + lvl.slice(1))}</option>`);
        }
        effortSel.innerHTML = eOpts.join('');
        effortSel.value = info.effort_levels.includes(effortValue) ? effortValue : '';
        effortWrap.classList.remove('hidden');
      } else {
        effortSel.innerHTML = '<option value="">Default</option>';
        effortSel.value = '';
        effortWrap.classList.add('hidden');
      }
      const agentBtn = document.getElementById('btn-term-launch-agent');
      if (agentBtn) {
        const label = info ? info.name : effID;
        const effStr = effortSel.value ? ` · ${effortSel.value}` : '';
        agentBtn.title = `Launch ${label}${effStr} in terminal`;
      }
    };

    syncEffort(currentProv, currentEffort);
    provSel.dataset.defaultId = defaultID;
    provSel._syncEffort = syncEffort;
  } catch {
    provSel.innerHTML = '<option value="">Default</option>';
    effortWrap.classList.add('hidden');
  }
}

async function openTaskModal(taskId) {
  state.currentTaskId = taskId;
  try {
    const d = await api().GetTaskDetail(taskId);
    if (state.currentTaskId !== taskId) return;
    const t = d.task;
    state.currentTaskTitle = t.title;
    document.getElementById('td-id').textContent = t.id;
    document.getElementById('td-project').textContent = t.project_slug;
    document.getElementById('td-title').value = t.title;
    document.getElementById('td-priority').value = String(t.priority);
    document.getElementById('td-assignee').value = t.assignee;
    await loadCardAgentSelectors(t);
    document.getElementById('td-body').value = t.body || '';
    document.getElementById('td-summary').value = t.summary || '';
    document.getElementById('td-extra-tools').value = t.extra_allowed_tools || '';
    renderToolPresets('td-tool-presets', 'td-extra-tools');
    setMdFieldMode('body', false);
    setMdFieldMode('summary', false);

    syncTaskModalStatusUI(t, { resetReply: true });

    // Quick external URL chips (PR URL + URLs found in body/summary/blocked_reason/messages/parent)
    const linksBar = document.getElementById('td-links-bar');
    const msgTexts = (d.messages || []).map(m => m.body || '').join('\n');
    const parentTask = d.parent ? state.tasks.find(x => x.id === d.parent.id) : null;
    const parentTexts = parentTask ? [parentTask.pr_url || '', parentTask.body || '', parentTask.summary || ''].join('\n') : '';
    const urls = extractURLs([t.pr_url || '', t.title || '', t.body || '', t.summary || '', t.blocked_reason || '', msgTexts, parentTexts].join('\n'));
    if (urls.length > 0) {
      linksBar.innerHTML = '';
      urls.forEach(u => {
        const info = classifyGitHubURL(u);
        const chip = document.createElement('button');
        chip.type = 'button';
        chip.className = 'ext-link-chip';
        chip.textContent = `↗ ${info.label}`;
        chip.title = info.title;
        chip.onclick = () => api().OpenURL(u);
        linksBar.appendChild(chip);
      });
      linksBar.classList.remove('hidden');
    } else {
      linksBar.classList.add('hidden');
    }

    const relBox = document.getElementById('td-relations');
    const relParts = [];
    if (d.parent) {
      relParts.push(`<div><strong>Parent:</strong> <a class="mono rel-link" data-open-task="${esc(d.parent.id)}">${esc(d.parent.id)}</a>${esc(d.parent.title)} <span class="meta-text">(${esc(d.parent.status)})</span></div>`);
    }
    if (d.children && d.children.length > 0) {
      relParts.push(`<div><strong>Children:</strong> ${d.children.map(c => `<a class="mono rel-link" data-open-task="${esc(c.id)}">${esc(c.id)}</a>${esc(c.title)} <span class="meta-text">(${esc(c.status)})</span>`).join(' · ')}</div>`);
    }
    if (d.depends_on && d.depends_on.length > 0) {
      relParts.push(`<div><strong>Depends on:</strong> ${d.depends_on.map(c => `<a class="mono rel-link" data-open-task="${esc(c.id)}">${esc(c.id)}</a>${esc(c.title)} <span class="meta-text">(${esc(c.status)})</span>`).join(' · ')}</div>`);
    }
    if (relParts.length > 0) {
      relBox.innerHTML = relParts.join('');
      relBox.querySelectorAll('[data-open-task]').forEach(a => {
        a.onclick = (e) => {
          e.preventDefault();
          openTaskModal(a.dataset.openTask);
        };
      });
      relBox.classList.remove('hidden');
    } else {
      relBox.classList.add('hidden');
    }

    // Messages
    const msgList = document.getElementById('td-messages');
    msgList.innerHTML = '';
    for (const m of (d.messages || [])) {
      const mEl = document.createElement('div');
      mEl.className = `msg-item ${String(m.author || '').replace(/[^a-z0-9_-]/gi, '').toLowerCase() || 'user'}`;
      mEl.innerHTML = `
        <div class="msg-meta"><strong>${esc(m.author)}</strong> · ${fmtTimeHtml(m.created_at)}</div>
        <div class="msg-body md-view" style="border:none;background:transparent;padding:0;">${renderMarkdown(stripAnsi(m.body))}</div>
      `;
      msgList.appendChild(mEl);
    }

    // Events (human-readable!)
    const evList = document.getElementById('td-events-list');
    evList.innerHTML = '';
    for (const ev of (d.events || [])) {
      evList.appendChild(renderEventCard(ev));
    }

    document.getElementById('td-branch-info').textContent = t.branch ? `${t.branch} → ${d.project.base_branch}` : 'No worktree branch yet';

    switchTab('details');
    document.getElementById('task-modal').classList.remove('hidden');
  } catch (err) {
    toast(`Failed to load task: ${err}`, 'error');
  }
}

function switchTab(tabName) {
  const modal = document.getElementById('task-modal');
  if (!modal) return;
  modal.querySelectorAll('.modal-tabs .tab').forEach(b => {
    b.classList.toggle('active', b.dataset.tab === tabName);
  });
  modal.querySelectorAll('.tab-panel').forEach(p => {
    p.classList.toggle('active', p.id === `tab-${tabName}`);
  });
  const modalBox = modal.querySelector('.modal');
  if (modalBox) {
    modalBox.classList.toggle('diff-wide', tabName === 'diff');
    modalBox.classList.toggle('term-wide', tabName === 'terminal');
  }
  if (tabName === 'diff' && state.currentTaskId) {
    state.selectedDiffFile = -1;
    loadDiff(state.currentTaskId);
  }
  if (tabName === 'log' && state.currentTaskId) loadLog(state.currentTaskId);
  if (tabName === 'terminal' && state.currentTaskId) {
    openTerminalTab(state.currentTaskId);
  }
}

async function loadDiff(taskId) {
  const container = document.getElementById('td-diff-view');
  const wtBar = document.getElementById('td-wt-status');
  const commitBar = document.getElementById('td-commit-bar');
  container.innerHTML = '<div class="meta-text" style="padding:16px;">Loading diff...</div>';
  try {
    const [diffText, wt] = await Promise.all([
      api().GetTaskDiff(taskId),
      api().GetWorktreeStatus(taskId),
    ]);
    state.lastDiffText = diffText;
    const commitsHtml = wt && wt.commits && wt.commits.length > 0
      ? `<div class="wt-commits">${wt.commits.map(c => esc(c)).join('<br>')}</div>`
      : '';
    if (wt && wt.has_uncommitted) {
      wtBar.className = 'wt-status-bar';
      wtBar.innerHTML = `Uncommitted changes detected${wt.ahead_commits ? ` · ${wt.ahead_commits} commit(s) ahead` : ''}${commitsHtml}`;
      commitBar.classList.remove('hidden');
      const msgEl = document.getElementById('td-commit-msg');
      if (!msgEl.value) msgEl.value = state.currentTaskTitle || `Update ${taskId}`;
    } else if (wt && wt.ahead_commits > 0) {
      wtBar.className = 'wt-status-bar clean';
      wtBar.innerHTML = `Clean working tree · ${wt.ahead_commits} commit(s) ahead of base branch${commitsHtml}`;
      commitBar.classList.add('hidden');
    } else {
      wtBar.classList.add('hidden');
      commitBar.classList.add('hidden');
    }
    renderDiffView();
  } catch (err) {
    container.innerHTML = `<div class="meta-text" style="color:var(--red);padding:16px;">Diff error: ${esc(err)}</div>`;
  }
}

async function loadLog(taskId, selectedAttempt = 0) {
  const view = document.getElementById('td-log-view');
  const sel = document.getElementById('td-log-attempt');
  view.textContent = 'Loading log...';
  try {
    let attempts = [];
    if (typeof api().ListTaskLogs === 'function') {
      attempts = (await api().ListTaskLogs(taskId)) || [];
    }
    if (sel && attempts.length > 0) {
      const target = selectedAttempt > 0 && attempts.includes(selectedAttempt)
        ? selectedAttempt
        : attempts[attempts.length - 1];
      sel.innerHTML = attempts
        .slice()
        .reverse()
        .map(n => `<option value="${n}">Attempt #${n}</option>`)
        .join('');
      sel.value = String(target);
      sel.classList.remove('hidden');
      const log = await api().GetTaskLogAttempt(taskId, target);
      view.textContent = stripAnsi(log) || 'No worker log recorded for this attempt yet.';
      return;
    }
    if (sel) {
      sel.classList.add('hidden');
      sel.innerHTML = '';
    }
    const log = await api().GetTaskLog(taskId);
    view.textContent = stripAnsi(log) || 'No worker log recorded for this task yet.';
  } catch (err) {
    view.textContent = `Log error: ${err}`;
  }
}


// --- Repo Modal ---
function openRepoModal(existing = null) {
  state.editingRepoSlug = existing ? existing.slug : null;
  document.getElementById('repo-modal-title').textContent = existing ? `Edit Repository: ${existing.name}` : 'Add Repository';
  document.getElementById('rp-path').value = existing ? existing.repo_path : '';
  document.getElementById('rp-path').disabled = !!existing;
  document.getElementById('btn-pick-folder').disabled = !!existing;
  document.getElementById('rp-name').value = existing ? existing.name : '';
  document.getElementById('rp-branch').value = existing ? existing.base_branch : 'main';
  document.getElementById('rp-tools').value = existing ? existing.allowed_tools : 'Read,Edit,Write,Grep,Glob,mcp__kabanx__*,Bash(git diff *),Bash(git status *)';
  const verifyEl = document.getElementById('rp-verify-cmd');
  if (verifyEl) verifyEl.value = existing ? (existing.verify_cmd || '') : '';
  renderToolPresets('rp-tool-presets', 'rp-tools');
  document.getElementById('rp-active').checked = existing ? !!existing.active : true;
  document.getElementById('btn-delete-repo').classList.toggle('hidden', !existing);
  document.getElementById('repo-modal').classList.remove('hidden');
}

function updateBulkBar() {
  const bar = document.getElementById('bulk-bar');
  const cnt = document.getElementById('bulk-count');
  if (!bar || !cnt) return;
  const n = state.selectedTasks.size;
  cnt.textContent = `${n} selected`;
  bar.classList.toggle('hidden', n === 0);
}

async function openCreateTaskModal() {
  if (state.projects.length === 0) {
    toast('Add a repository first before creating tasks.', 'error');
    openRepoModal();
    return;
  }
  const sel = document.getElementById('ct-project');
  sel.innerHTML = state.projects.map(p => `<option value="${esc(p.slug)}">${esc(p.name)} (${esc(p.slug)})</option>`).join('');
  if (state.filterProject) sel.value = state.filterProject;
  const tplSel = document.getElementById('ct-template');
  if (tplSel && typeof api().GetTaskTemplates === 'function') {
    try {
      state.templates = (await api().GetTaskTemplates()) || [];
      tplSel.innerHTML = '<option value="">None</option>' +
        state.templates.map(tpl => `<option value="${esc(tpl.id)}">${esc(tpl.name)}</option>`).join('');
      tplSel.value = '';
    } catch {}
  }
  document.getElementById('ct-title').value = '';
  document.getElementById('ct-body').value = '';
  document.getElementById('ct-parent').value = '';
  document.getElementById('ct-status').value = 'ready';
  document.getElementById('ct-priority').value = '2';
  document.getElementById('create-task-modal').classList.remove('hidden');
}

async function refreshModelDropdown(providerID, selectedModel = '') {
  const sel = document.getElementById('set-worker-model');
  sel.innerHTML = '<option value="">Loading models...</option>';
  try {
    const models = await api().ListProviderModels(providerID);
    const list = Array.isArray(models) ? models : [];
    const opts = ['<option value="">Default (CLI auto)</option>'];
    const foundSelected = !selectedModel || list.some(m => m.id === selectedModel);
    for (const m of list) {
      const label = m.label && m.label !== m.id ? `${m.label} (${m.id})` : m.id;
      opts.push(`<option value="${esc(m.id)}">${esc(label)}</option>`);
    }
    if (!foundSelected) {
      opts.push(`<option value="${esc(selectedModel)}">${esc(selectedModel)} (saved)</option>`);
    }
    sel.innerHTML = opts.join('');
    sel.value = selectedModel || '';
  } catch {
    sel.innerHTML = '<option value="">Default (CLI auto)</option>';
  }
}

let settingsState = {
  activeTab: 'general',
  providers: [],
  defaultProvider: 'claude',
  disabledProviders: new Set(),
  mcpServers: [],
  editingMCPIdx: -1,
  defaultPerms: { worker: '', manager: '', discovery: '' },
  defaultPrompts: { worker: '', manager: '', discovery: '' },
  syncSchedule: {
    local_sync: '30m',
    quick_github_sync: '1h',
    full_github_sync: 'daily',
    last_local_run_at: 0,
    last_quick_run_at: 0,
    last_full_run_at: 0,
    custom_syncs: [],
  },
  editingSyncIdx: -1,
};

function formatSyncLastRun(ts) {
  if (!ts) return 'Last run: Never';
  return `Last run: ${new Date(ts * 1000).toLocaleString()}`;
}

function renderCustomSyncsList() {
  const listEl = document.getElementById('set-sync-custom-list');
  if (!listEl) return;
  const items = settingsState.syncSchedule.custom_syncs || [];
  listEl.innerHTML = '';
  if (items.length === 0) {
    listEl.innerHTML = '<div class="dir-empty">No additional LLM prompt syncs configured.</div>';
    return;
  }
  const scheduleOpts = [
    ['off', 'Off'],
    ['30m', '30 minutes'],
    ['1h', '1 hour'],
    ['2h', '2 hours'],
    ['4h', '4 hours'],
    ['daily', 'Daily'],
  ];
  items.forEach((item, idx) => {
    const row = document.createElement('div');
    row.className = 'dir-item';
    row.style.cssText = 'align-items:center; gap:10px; flex-wrap:wrap;';
    const preview = (item.prompt || '').replace(/\s+/g, ' ').trim();
    const shortPreview = preview.length > 90 ? preview.slice(0, 90) + '...' : preview;
    const optsHtml = scheduleOpts.map(([val, lbl]) =>
      `<option value="${val}" ${item.schedule === val ? 'selected' : ''}>${lbl}</option>`
    ).join('');
    row.innerHTML = `
      <div style="flex:1; min-width:200px;">
        <strong>${esc(item.name || item.id)}</strong>
        <div class="meta-text">${esc(shortPreview || 'No prompt configured')}</div>
        <div class="meta-text">${esc(formatSyncLastRun(item.last_run_at))}</div>
      </div>
      <div class="actions-row" style="align-items:center;">
        <select data-sync-sched="${idx}">${optsHtml}</select>
        <button type="button" class="btn btn-secondary btn-sm" data-sync-run="${idx}">Run Now</button>
        <button type="button" class="btn btn-secondary btn-sm" data-sync-edit="${idx}">Edit</button>
        <button type="button" class="btn btn-danger btn-sm" data-sync-del="${idx}">Delete</button>
      </div>
    `;
    row.querySelector('[data-sync-sched]').onchange = (e) => {
      settingsState.syncSchedule.custom_syncs[idx].schedule = e.target.value;
    };
    row.querySelector('[data-sync-run]').onclick = async () => {
      try {
        await api().SaveDiscoveryConfig(collectDiscoverCfg());
        await api().SaveSyncScheduleConfig(collectSyncScheduleCfg());
        await api().StartCustomSync(item.id);
        toast(`Started custom sync: ${item.name}`, 'ok');
      } catch (err) {
        toast(`Custom sync failed: ${err}`, 'error');
      }
    };
    row.querySelector('[data-sync-edit]').onclick = () => openCustomSyncEditor(idx);
    row.querySelector('[data-sync-del]').onclick = () => {
      settingsState.syncSchedule.custom_syncs.splice(idx, 1);
      renderCustomSyncsList();
    };
    listEl.appendChild(row);
  });
}

function openCustomSyncEditor(idx) {
  settingsState.editingSyncIdx = idx;
  const editor = document.getElementById('set-sync-custom-editor');
  const titleEl = document.getElementById('set-sync-editor-title');
  const isEdit = idx >= 0 && settingsState.syncSchedule.custom_syncs[idx];
  const item = isEdit
    ? settingsState.syncSchedule.custom_syncs[idx]
    : { id: '', name: '', schedule: '4h', prompt: '', last_run_at: 0 };
  titleEl.textContent = isEdit ? `Edit Custom Sync: ${item.name}` : 'Add Custom Sync';
  document.getElementById('sync-ed-name').value = item.name || '';
  document.getElementById('sync-ed-schedule').value = item.schedule || '4h';
  document.getElementById('sync-ed-prompt').value = item.prompt || '';
  editor.classList.remove('hidden');
}

function applyCustomSyncEditor() {
  const name = document.getElementById('sync-ed-name').value.trim();
  const schedule = document.getElementById('sync-ed-schedule').value || 'off';
  const prompt = document.getElementById('sync-ed-prompt').value.trim();
  if (!name) {
    toast('Custom sync name is required', 'error');
    return;
  }
  if (!prompt) {
    toast('Custom sync prompt is required', 'error');
    return;
  }
  if (settingsState.editingSyncIdx >= 0 && settingsState.syncSchedule.custom_syncs[settingsState.editingSyncIdx]) {
    const existing = settingsState.syncSchedule.custom_syncs[settingsState.editingSyncIdx];
    settingsState.syncSchedule.custom_syncs[settingsState.editingSyncIdx] = {
      ...existing,
      name,
      schedule,
      prompt,
    };
  } else {
    const id = 'sync_' + Math.random().toString(36).slice(2, 10);
    settingsState.syncSchedule.custom_syncs.push({
      id,
      name,
      schedule,
      prompt,
      last_run_at: 0,
    });
  }
  document.getElementById('set-sync-custom-editor').classList.add('hidden');
  renderCustomSyncsList();
}

function collectSyncScheduleCfg() {
  return {
    local_sync: document.getElementById('set-sync-local').value || '30m',
    quick_github_sync: document.getElementById('set-sync-quick-gh').value || '1h',
    full_github_sync: document.getElementById('set-sync-full-gh').value || 'daily',
    last_local_run_at: settingsState.syncSchedule.last_local_run_at || 0,
    last_quick_run_at: settingsState.syncSchedule.last_quick_run_at || 0,
    last_full_run_at: settingsState.syncSchedule.last_full_run_at || 0,
    custom_syncs: (settingsState.syncSchedule.custom_syncs || []).map(item => ({ ...item })),
  };
}

function renderSettingsAgentsList() {
  const listEl = document.getElementById('set-agents-list');
  if (!listEl) return;
  const providers = settingsState.providers || [];
  listEl.innerHTML = '';

  const optsHtml = (includeSame) =>
    (includeSame ? '<option value="">Same as Default Worker</option>' : '') +
    providers.map(p => {
      const enabled = p.found && !settingsState.disabledProviders.has(p.id);
      const suffix = !p.found ? ' (not installed)' : (!enabled ? ' (disabled)' : '');
      return `<option value="${esc(p.id)}" ${enabled ? '' : 'disabled'}>${esc(p.name)}${suffix}</option>`;
    }).join('');

  const workerSel = document.getElementById('set-worker-provider');
  const mgrSel = document.getElementById('set-manager-provider');
  const discSel = document.getElementById('set-discover-provider');
  const prevMgr = mgrSel.value;
  const prevDisc = discSel.value;

  workerSel.innerHTML = optsHtml(false);
  workerSel.value = settingsState.defaultProvider;
  mgrSel.innerHTML = optsHtml(true);
  mgrSel.value = prevMgr && !settingsState.disabledProviders.has(prevMgr) ? prevMgr : '';
  discSel.innerHTML = optsHtml(true);
  discSel.value = prevDisc && !settingsState.disabledProviders.has(prevDisc) ? prevDisc : '';

  for (const p of providers) {
    const isDefault = p.id === settingsState.defaultProvider;
    const isEnabled = p.found && !settingsState.disabledProviders.has(p.id);
    const row = document.createElement('div');
    row.className = `dir-item agent-row${p.found && !isEnabled ? ' is-disabled' : ''}`;
    const statusText = p.found
      ? `<span style="color:var(--green);font-weight:600;">Found</span> <span class="meta-text">${esc(p.path)}</span>`
      : `<span class="meta-text">Not installed (${esc(p.binary)})</span>`;
    const effortNote = p.supports_effort && Array.isArray(p.effort_levels)
      ? `<div class="mcp-row-sub">Work levels: ${esc(p.effort_levels.join(', '))}</div>`
      : '';
    const defaultCtrl = isDefault
      ? `<span class="agent-default-badge">Default</span>`
      : (isEnabled
        ? `<button type="button" class="btn btn-secondary btn-sm" data-set-default="${esc(p.id)}">Set Default</button>`
        : '');

    row.innerHTML = `
      <div class="agent-row-info">
        <div><strong>${esc(p.name)}</strong> · ${statusText}</div>
        ${effortNote}
      </div>
      <div class="agent-row-controls">
        ${defaultCtrl}
        <label class="agent-switch" title="${isDefault ? 'Default agent must stay enabled' : (p.found ? 'Enable or disable this agent' : 'Agent CLI is not installed')}">
          <input type="checkbox" data-toggle-agent="${esc(p.id)}" ${isEnabled ? 'checked' : ''} ${(!p.found || isDefault) ? 'disabled' : ''} />
          <span>${isEnabled ? 'Enabled' : (p.found ? 'Disabled' : 'Off')}</span>
        </label>
      </div>
    `;

    const defBtn = row.querySelector('[data-set-default]');
    if (defBtn) {
      defBtn.onclick = () => {
        settingsState.defaultProvider = p.id;
        settingsState.disabledProviders.delete(p.id);
        renderSettingsAgentsList();
        refreshModelDropdown(p.id, '');
      };
    }
    const toggleCb = row.querySelector('[data-toggle-agent]');
    if (toggleCb) {
      toggleCb.onchange = () => {
        if (toggleCb.checked) {
          settingsState.disabledProviders.delete(p.id);
        } else {
          if (p.id === settingsState.defaultProvider) {
            toggleCb.checked = true;
            return;
          }
          settingsState.disabledProviders.add(p.id);
        }
        renderSettingsAgentsList();
      };
    }
    listEl.appendChild(row);
  }
}

function switchSettingsTab(tabName) {
  settingsState.activeTab = tabName;
  const modal = document.getElementById('settings-modal');
  if (!modal) return;
  modal.querySelectorAll('#settings-tabs .tab').forEach(b => {
    b.classList.toggle('active', b.dataset.stab === tabName);
  });
  modal.querySelectorAll('.tab-panel').forEach(p => {
    p.classList.toggle('active', p.id === `stab-${tabName}`);
  });
}

function updateMCPConflictWarning() {
  const warn = document.getElementById('set-mcp-conflict-warn');
  if (!warn) return;
  const hasConflict = settingsState.mcpServers.some(s => {
    if (s.builtin || s.id === 'kabanx') return false;
    return !(s.enabled_worker === s.enabled_manager && s.enabled_manager === s.enabled_discovery);
  });
  warn.classList.toggle('hidden', !hasConflict);
}

function renderMCPList() {
  const listEl = document.getElementById('set-mcp-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  settingsState.mcpServers.forEach((srv, idx) => {
    const isBuiltin = !!srv.builtin || srv.id === 'kabanx';
    const row = document.createElement('div');
    row.className = 'mcp-row';
    const sub = isBuiltin
      ? 'Managed automatically (kabanx mcp --db ...)'
      : (srv.transport === 'stdio'
          ? `${srv.command} ${(srv.args || []).join(' ')}`.trim()
          : srv.url || '');
    const badge = isBuiltin
      ? '<span class="strategy-badge per-run">Required</span>'
      : `<span class="strategy-badge">${esc(srv.transport || 'stdio')}</span>`;
    const lockedAttr = isBuiltin ? 'disabled checked' : '';
    const wChecked = isBuiltin || srv.enabled_worker ? 'checked' : '';
    const mChecked = isBuiltin || srv.enabled_manager ? 'checked' : '';
    const dChecked = isBuiltin || srv.enabled_discovery ? 'checked' : '';
    row.innerHTML = `
      <div class="mcp-row-info">
        <div class="mcp-row-title"><strong>${esc(srv.name || srv.id)}</strong> <span class="mono meta-text">${esc(srv.id)}</span> ${badge}</div>
        <div class="mcp-row-sub">${esc(sub)}</div>
      </div>
      <div class="mcp-toggles">
        <label class="mcp-toggle ${isBuiltin ? 'locked' : ''}" title="${isBuiltin ? 'kabanx MCP is always enabled' : 'Enable for Worker agents'}">
          <input type="checkbox" data-mcp-role="enabled_worker" data-idx="${idx}" ${isBuiltin ? lockedAttr : wChecked} /> Worker
        </label>
        <label class="mcp-toggle ${isBuiltin ? 'locked' : ''}" title="${isBuiltin ? 'kabanx MCP is always enabled' : 'Enable for Manager agent'}">
          <input type="checkbox" data-mcp-role="enabled_manager" data-idx="${idx}" ${isBuiltin ? lockedAttr : mChecked} /> Manager
        </label>
        <label class="mcp-toggle ${isBuiltin ? 'locked' : ''}" title="${isBuiltin ? 'kabanx MCP is always enabled' : 'Enable for Discovery agent'}">
          <input type="checkbox" data-mcp-role="enabled_discovery" data-idx="${idx}" ${isBuiltin ? lockedAttr : dChecked} /> Discovery
        </label>
        ${isBuiltin ? '' : `<button type="button" class="btn btn-secondary btn-sm" data-mcp-edit="${idx}">Edit</button><button type="button" class="btn btn-danger btn-sm" data-mcp-del="${idx}">&times;</button>`}
      </div>
    `;
    if (!isBuiltin) {
      row.querySelectorAll('[data-mcp-role]').forEach(cb => {
        cb.onchange = () => {
          settingsState.mcpServers[idx][cb.dataset.mcpRole] = cb.checked;
          updateMCPConflictWarning();
        };
      });
      const editBtn = row.querySelector('[data-mcp-edit]');
      if (editBtn) editBtn.onclick = () => openMCPEditor(idx);
      const delBtn = row.querySelector('[data-mcp-del]');
      if (delBtn) delBtn.onclick = () => {
        settingsState.mcpServers.splice(idx, 1);
        renderMCPList();
      };
    }
    listEl.appendChild(row);
  });
  updateMCPConflictWarning();
}

function toggleMCPEditorTransport() {
  const tr = document.getElementById('mcp-ed-transport').value;
  const isStdio = tr === 'stdio';
  document.getElementById('mcp-ed-stdio-fields').classList.toggle('hidden', !isStdio);
  document.getElementById('mcp-ed-http-fields').classList.toggle('hidden', isStdio);
}

function parseKVLines(raw, sep) {
  const out = {};
  (raw || '').split('\n').forEach(line => {
    const t = line.trim();
    if (!t) return;
    const i = t.indexOf(sep);
    if (i <= 0) return;
    out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  });
  return out;
}

function formatKVLines(obj, sep) {
  return Object.entries(obj || {}).map(([k, v]) => `${k}${sep}${v}`).join('\n');
}

function openMCPEditor(idx) {
  settingsState.editingMCPIdx = idx;
  const editor = document.getElementById('set-mcp-editor');
  const isEdit = idx >= 0 && settingsState.mcpServers[idx];
  const srv = isEdit ? settingsState.mcpServers[idx] : {
    id: '', name: '', transport: 'stdio', command: '', args: [], env: {}, url: '', headers: {},
    enabled_worker: true, enabled_manager: false, enabled_discovery: false,
  };
  document.getElementById('set-mcp-editor-title').textContent = isEdit ? `Edit MCP Server: ${srv.id}` : 'Add MCP Server';
  document.getElementById('mcp-ed-id').value = srv.id || '';
  document.getElementById('mcp-ed-id').disabled = isEdit;
  document.getElementById('mcp-ed-name').value = srv.name || '';
  document.getElementById('mcp-ed-transport').value = srv.transport || 'stdio';
  document.getElementById('mcp-ed-cmd').value = srv.command || '';
  document.getElementById('mcp-ed-args').value = (srv.args || []).join(' ');
  document.getElementById('mcp-ed-env').value = formatKVLines(srv.env, '=');
  document.getElementById('mcp-ed-url').value = srv.url || '';
  document.getElementById('mcp-ed-headers').value = formatKVLines(srv.headers, ': ');
  document.getElementById('mcp-ed-worker').checked = !!srv.enabled_worker;
  document.getElementById('mcp-ed-manager').checked = !!srv.enabled_manager;
  document.getElementById('mcp-ed-discovery').checked = !!srv.enabled_discovery;
  toggleMCPEditorTransport();
  editor.classList.remove('hidden');
}

function applyMCPEditor() {
  const id = document.getElementById('mcp-ed-id').value.trim().toLowerCase();
  const name = document.getElementById('mcp-ed-name').value.trim() || id;
  const transport = document.getElementById('mcp-ed-transport').value;
  if (!id || !/^[a-z0-9][a-z0-9_-]*$/.test(id)) {
    toast('MCP ID must use lowercase letters, digits, hyphens, or underscores', 'error');
    return;
  }
  if (id === 'kabanx') {
    toast('kabanx is a built-in server and cannot be overridden', 'error');
    return;
  }
  const srv = {
    id,
    name,
    transport,
    command: '',
    args: [],
    env: {},
    url: '',
    headers: {},
    builtin: false,
    enabled_worker: document.getElementById('mcp-ed-worker').checked,
    enabled_manager: document.getElementById('mcp-ed-manager').checked,
    enabled_discovery: document.getElementById('mcp-ed-discovery').checked,
  };
  if (transport === 'stdio') {
    srv.command = document.getElementById('mcp-ed-cmd').value.trim();
    if (!srv.command) {
      toast('Command is required for stdio MCP servers', 'error');
      return;
    }
    const rawArgs = document.getElementById('mcp-ed-args').value.trim();
    srv.args = rawArgs ? rawArgs.split(/\s+/) : [];
    srv.env = parseKVLines(document.getElementById('mcp-ed-env').value, '=');
  } else {
    srv.url = document.getElementById('mcp-ed-url').value.trim();
    if (!/^https?:\/\//.test(srv.url)) {
      toast('Valid http:// or https:// URL is required', 'error');
      return;
    }
    srv.headers = parseKVLines(document.getElementById('mcp-ed-headers').value, ':');
  }
  if (settingsState.editingMCPIdx >= 0) {
    settingsState.mcpServers[settingsState.editingMCPIdx] = srv;
  } else {
    if (settingsState.mcpServers.some(s => s.id === id)) {
      toast(`MCP server "${id}" already exists`, 'error');
      return;
    }
    settingsState.mcpServers.push(srv);
  }
  document.getElementById('set-mcp-editor').classList.add('hidden');
  renderMCPList();
}

async function openSettingsModal() {
  try {
    const [diag, providers, aiCfg, perms, defPerms, mcpCfg, prompts, defPrompts, coreW, coreM, coreD, syncCfg, discCfg] = await Promise.all([
      api().GetDiagnostics(),
      api().ListAIProviders(),
      api().GetAIConfig(),
      api().GetRoleToolPermissions(),
      api().GetDefaultRoleToolPermissions(),
      api().GetMCPConfig(),
      api().GetPromptConfig(),
      api().GetDefaultPromptConfig(),
      api().GetCorePromptPreview('worker'),
      api().GetCorePromptPreview('manager'),
      api().GetCorePromptPreview('discovery'),
      api().GetSyncScheduleConfig(),
      api().GetDiscoveryConfig(),
    ]);

    settingsState.defaultPerms = defPerms || { worker: '', manager: '', discovery: '' };
    settingsState.defaultPrompts = defPrompts || { worker: '', manager: '', discovery: '' };
    settingsState.mcpServers = (mcpCfg && Array.isArray(mcpCfg.servers) ? mcpCfg.servers : []).map(s => ({ ...s }));
    settingsState.syncSchedule = {
      local_sync: (syncCfg && syncCfg.local_sync) || '30m',
      quick_github_sync: (syncCfg && syncCfg.quick_github_sync) || '1h',
      full_github_sync: (syncCfg && syncCfg.full_github_sync) || 'daily',
      last_local_run_at: (syncCfg && syncCfg.last_local_run_at) || 0,
      last_quick_run_at: (syncCfg && syncCfg.last_quick_run_at) || 0,
      last_full_run_at: (syncCfg && syncCfg.last_full_run_at) || 0,
      custom_syncs: (syncCfg && Array.isArray(syncCfg.custom_syncs) ? syncCfg.custom_syncs : []).map(item => ({ ...item })),
    };
    discoverCfg = {
      workspace_dirs: (discCfg && discCfg.workspace_dirs) || [],
      docs_dirs: (discCfg && discCfg.docs_dirs) || [],
      include_github: !discCfg || discCfg.include_github !== false,
      include_claude_md: !discCfg || discCfg.include_claude_md !== false,
      prompt: (discCfg && discCfg.prompt) || '',
      default_status: (discCfg && discCfg.default_status) || 'triage',
      schedule_mode: (discCfg && discCfg.schedule_mode) || 'off',
      schedule_quick_gh: !discCfg || discCfg.schedule_quick_gh !== false,
      auto_triage: !!(discCfg && discCfg.auto_triage),
      last_run_at: (discCfg && discCfg.last_run_at) || 0,
    };

    // Discovery / Sync
    document.getElementById('disc-prompt').value = discoverCfg.prompt;
    document.getElementById('disc-github').checked = discoverCfg.include_github;
    document.getElementById('disc-claude-md').checked = discoverCfg.include_claude_md;
    document.getElementById('disc-default-status').value = discoverCfg.default_status;
    document.getElementById('disc-auto-triage').checked = discoverCfg.auto_triage;
    const lastEl = document.getElementById('disc-last-run');
    if (discoverCfg.last_run_at) {
      lastEl.innerHTML = `Last successful sync: ${fmtTimeHtml(discoverCfg.last_run_at)}`;
    } else {
      lastEl.textContent = 'No sync completed yet.';
    }
    renderDiscoverDirs();
    document.getElementById('set-sync-local').value = settingsState.syncSchedule.local_sync;
    document.getElementById('set-sync-quick-gh').value = settingsState.syncSchedule.quick_github_sync;
    document.getElementById('set-sync-full-gh').value = settingsState.syncSchedule.full_github_sync;
    document.getElementById('set-sync-local-last').textContent = formatSyncLastRun(settingsState.syncSchedule.last_local_run_at);
    document.getElementById('set-sync-quick-last').textContent = formatSyncLastRun(settingsState.syncSchedule.last_quick_run_at);
    document.getElementById('set-sync-full-last').textContent = formatSyncLastRun(settingsState.syncSchedule.last_full_run_at);
    document.getElementById('set-sync-custom-editor').classList.add('hidden');
    renderCustomSyncsList();
    await updateDiscoverStatusUI();

    // General
    document.getElementById('set-max-workers').value = diag.max_workers || 3;
    settingsState.providers = providers || [];
    settingsState.defaultProvider = aiCfg.worker_provider || 'claude';
    settingsState.disabledProviders = new Set((aiCfg.disabled_providers || []).map(x => String(x).toLowerCase()));
    // Pre-populate manager/discovery values before renderSettingsAgentsList preserves them
    document.getElementById('set-manager-provider').innerHTML = '<option value="">Same as Default Worker</option>' +
      settingsState.providers.map(p => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join('');
    document.getElementById('set-manager-provider').value = aiCfg.manager_provider || '';
    const mgrModelEl = document.getElementById('set-manager-model');
    if (mgrModelEl) mgrModelEl.value = aiCfg.manager_model || '';
    document.getElementById('set-discover-provider').innerHTML = '<option value="">Same as Default Worker</option>' +
      settingsState.providers.map(p => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join('');
    document.getElementById('set-discover-provider').value = aiCfg.discover_provider || '';
    const discModelEl = document.getElementById('set-discover-model');
    if (discModelEl) discModelEl.value = aiCfg.discover_model || '';
    renderSettingsAgentsList();
    await refreshModelDropdown(settingsState.defaultProvider, aiCfg.worker_model || '');

    // Tool Permissions
    document.getElementById('set-perm-worker').value = perms.worker || '';
    document.getElementById('set-perm-manager').value = perms.manager || '';
    document.getElementById('set-perm-discovery').value = perms.discovery || '';
    renderToolPresets('set-perm-worker-presets', 'set-perm-worker');
    renderToolPresets('set-perm-manager-presets', 'set-perm-manager');
    renderToolPresets('set-perm-discovery-presets', 'set-perm-discovery');

    // MCP Servers
    document.getElementById('set-mcp-editor').classList.add('hidden');
    renderMCPList();
    const cliList = document.getElementById('set-mcp-cli-list');
    cliList.innerHTML = '';
    for (const p of (providers || [])) {
      const row = document.createElement('div');
      row.className = 'dir-item';
      const stratClass = p.mcp_strategy === 'per-run-flag' ? 'per-run' : 'global';
      const stratLabel = p.mcp_strategy === 'per-run-flag' ? 'Per-run flag' : (p.mcp_strategy === 'cli-reg' ? 'CLI reg' : 'Global file');
      const statusText = p.found ? `<span style="color:var(--green);font-weight:600;">Found</span>` : `<span class="meta-text">Not installed</span>`;
      row.innerHTML = `<div style="min-width:0;"><strong>${esc(p.name)}</strong> · ${statusText} <span class="strategy-badge ${stratClass}">${esc(stratLabel)}</span><div class="mcp-row-sub">${esc(p.mcp_config_path || '')} — ${esc(p.mcp_note || '')}</div></div>`;
      cliList.appendChild(row);
    }

    // Prompts (single textarea per role)
    document.getElementById('set-prompt-worker').value = prompts.worker ?? '';
    document.getElementById('set-prompt-manager').value = prompts.manager ?? '';
    document.getElementById('set-prompt-discovery').value = prompts.discovery ?? '';
    document.getElementById('set-core-worker').textContent = coreW || '';
    document.getElementById('set-core-manager').textContent = coreM || '';
    document.getElementById('set-core-discovery').textContent = coreD || '';

    // Diagnostics
    const listEl = document.getElementById('set-providers-list');
    listEl.innerHTML = '';
    for (const p of (providers || [])) {
      const row = document.createElement('div');
      row.className = 'dir-item';
      const statusBadge = p.found
        ? `<span style="color:var(--green);font-weight:600;">Found</span> <span class="meta-text">${esc(p.path)}</span>`
        : `<span class="meta-text">Not installed (${esc(p.binary)})</span>`;
      const regBtn = p.found && p.supports_mcp_reg
        ? `<button type="button" class="btn btn-secondary btn-sm" data-reg-mcp="${esc(p.id)}">Register MCP</button>`
        : '';
      row.innerHTML = `<div style="min-width:0;"><strong>${esc(p.name)}</strong> · ${statusBadge}</div>${regBtn}`;
      const btn = row.querySelector('[data-reg-mcp]');
      if (btn) {
        btn.onclick = async () => {
          btn.disabled = true;
          try {
            const msg = await api().RegisterProviderMCP(p.id);
            toast(msg, 'ok');
          } catch (err) {
            toast(`MCP register failed: ${err}`, 'error');
          } finally {
            btn.disabled = false;
          }
        };
      }
      listEl.appendChild(row);
    }

    document.getElementById('diag-info').innerHTML = `
      <div><strong>DB:</strong> ${esc(diag.db_path)}</div>
      <div><strong>Logs:</strong> ${esc(diag.logs_dir)}</div>
      <div><strong>Lock:</strong> ${esc(diag.lock_path)}</div>
      <div><strong>Executable:</strong> ${esc(diag.exe_path)}</div>
    `;
    await renderWorktreesDiagnostics();
    switchSettingsTab(settingsState.activeTab || 'general');
    document.getElementById('settings-modal').classList.remove('hidden');
  } catch (err) {
    toast(`Diagnostics error: ${err}`, 'error');
  }
}

async function renderWorktreesDiagnostics() {
  const listEl = document.getElementById('set-worktrees-list');
  if (!listEl || typeof api().ListWorktrees !== 'function') return;
  listEl.innerHTML = '';
  try {
    const items = (await api().ListWorktrees()) || [];
    if (items.length === 0) {
      listEl.innerHTML = '<div class="dir-empty">No temporary worktrees found.</div>';
      return;
    }
    for (const wt of items) {
      const row = document.createElement('div');
      row.className = 'dir-item';
      const tags = [];
      if (wt.orphan) tags.push('<span class="strategy-badge">orphan</span>');
      if (wt.dirty) tags.push('<span class="strategy-badge" style="color:var(--red);">dirty</span>');
      if (wt.ahead_commits > 0) tags.push(`<span class="strategy-badge">${wt.ahead_commits} ahead</span>`);
      row.innerHTML = `<div style="min-width:0;"><strong>${esc(wt.project_slug)}</strong> / <span class="mono">${esc(wt.task_id)}</span> <span class="meta-text">(${esc(wt.task_status)})</span> ${tags.join(' ')}<div class="mcp-row-sub">${esc(wt.path)}</div></div>`;
      listEl.appendChild(row);
    }
  } catch (err) {
    listEl.innerHTML = `<div class="dir-empty">Failed to list worktrees: ${esc(err)}</div>`;
  }
}

// --- Discover Modal ---
function renderDiscoverDirs() {
  const renderList = (elId, arr) => {
    const el = document.getElementById(elId);
    el.innerHTML = '';
    if (!arr || arr.length === 0) {
      el.innerHTML = '<div class="dir-empty">No folders added yet.</div>';
      return;
    }
    arr.forEach((dir, idx) => {
      const row = document.createElement('div');
      row.className = 'dir-item';
      row.innerHTML = `<span>${esc(dir)}</span><button class="btn-close" title="Remove" style="font-size:15px;">&times;</button>`;
      row.querySelector('button').onclick = () => {
        arr.splice(idx, 1);
        renderDiscoverDirs();
      };
      el.appendChild(row);
    });
  };
  renderList('disc-ws-list', discoverCfg.workspace_dirs);
  renderList('disc-docs-list', discoverCfg.docs_dirs);
}

function collectDiscoverCfg() {
  return {
    workspace_dirs: discoverCfg.workspace_dirs,
    docs_dirs: discoverCfg.docs_dirs,
    include_github: document.getElementById('disc-github').checked,
    include_claude_md: document.getElementById('disc-claude-md').checked,
    prompt: document.getElementById('disc-prompt').value,
    default_status: document.getElementById('disc-default-status').value,
    schedule_mode: discoverCfg.schedule_mode || 'off',
    schedule_quick_gh: discoverCfg.schedule_quick_gh !== false,
    auto_triage: document.getElementById('disc-auto-triage').checked,
    last_run_at: discoverCfg.last_run_at || 0,
  };
}

async function openOverviewModal() {
  try {
    // Always fetch full board (unfiltered) for the overview.
    const snap = await api().GetBoard('');
    const tasks = snap.tasks || [];
    const counts = { triage: 0, todo: 0, ready: 0, running: 0, blocked: 0, waiting: 0, review: 0, failed: 0, done: 0 };
    for (const t of tasks) {
      if (counts[t.status] !== undefined) counts[t.status]++;
    }

    const statsGrid = document.getElementById('ov-stats-grid');
    statsGrid.innerHTML = Object.entries(counts).map(([k, v]) => `
      <div class="ov-stat-card">
        <div class="ov-stat-num">${v}</div>
        <div class="ov-stat-label">${k}</div>
      </div>
    `).join('');

    const aiBox = document.getElementById('ov-ai-brief');
    if (state.lastAIBrief) {
      aiBox.innerHTML = renderMarkdown(state.lastAIBrief);
      aiBox.classList.remove('hidden');
    } else {
      aiBox.classList.add('hidden');
    }

    const byStatus = (st) => tasks
      .filter(t => t.status === st)
      .sort((a, b) => a.priority - b.priority || a.created_at - b.created_at);

    const makeSection = (title, list, max = 12) => {
      if (list.length === 0) return '';
      const rows = list.slice(0, max).map(t => `
        <div class="ov-row" data-open-task="${esc(t.id)}">
          <div class="ov-row-left">
            <span class="prio-badge prio-${t.priority}">P${t.priority}</span>
            <span class="project-badge">${esc(t.project_slug)}</span>
            <span class="ov-row-title">${esc(t.title)}</span>
          </div>
          <span class="mono meta-text">${esc(t.id)}</span>
        </div>
      `).join('');
      const more = list.length > max ? `<div class="meta-text" style="padding:4px 6px;">+${list.length - max} more</div>` : '';
      return `<div class="ov-section"><h4>${esc(title)} (${list.length})</h4>${rows}${more}</div>`;
    };

    // Per-project breakdown (exclude done and ignored)
    const projMap = {};
    for (const t of tasks) {
      if (t.status === 'done' || t.status === 'ignored') continue;
      if (!projMap[t.project_slug]) projMap[t.project_slug] = { open: 0, p1: 0, review: 0, blocked: 0, triage: 0 };
      const p = projMap[t.project_slug];
      p.open++;
      if (t.priority === 1) p.p1++;
      if (t.status === 'review') p.review++;
      if (t.status === 'blocked') p.blocked++;
      if (t.status === 'triage') p.triage++;
    }
    const projRows = Object.entries(projMap)
      .sort((a, b) => b[1].open - a[1].open)
      .map(([slug, st]) => `
        <div class="ov-row" data-filter-repo="${esc(slug)}">
          <div class="ov-row-left">
            <span class="project-badge">${esc(slug)}</span>
            <span class="meta-text">${st.open} open${st.p1 ? ` · ${st.p1} P1` : ''}${st.review ? ` · ${st.review} review` : ''}${st.blocked ? ` · ${st.blocked} blocked` : ''}${st.triage ? ` · ${st.triage} triage` : ''}</span>
          </div>
        </div>
      `).join('');

    const secEl = document.getElementById('ov-sections');
    secEl.innerHTML = [
      makeSection('Running Now', byStatus('running')),
      makeSection('Ready for Review', byStatus('review')),
      makeSection('Blocked — Needs Your Input', byStatus('blocked')),
      makeSection('Failed', byStatus('failed')),
      makeSection('Waiting on Others', byStatus('waiting')),
      makeSection('Waiting in Triage (Needs Approval)', byStatus('triage')),
      makeSection('Queued Ready', byStatus('ready')),
      projRows ? `<div class="ov-section"><h4>Open Work by Repository</h4>${projRows}</div>` : '',
    ].join('');

    secEl.querySelectorAll('[data-open-task]').forEach(row => {
      row.onclick = () => {
        document.getElementById('overview-modal').classList.add('hidden');
        openTaskModal(row.dataset.openTask);
      };
    });
    secEl.querySelectorAll('[data-filter-repo]').forEach(row => {
      row.onclick = () => {
        state.filterProject = row.dataset.filterRepo;
        document.getElementById('overview-modal').classList.add('hidden');
        refresh();
      };
    });

    document.getElementById('overview-modal').classList.remove('hidden');
  } catch (err) {
    toast(`Overview failed: ${err}`, 'error');
  }
}

async function updateDiscoverStatusUI() {
  if (!api()) return;
  try {
    const st = await api().GetDiscoveryStatus();
    const bar = document.getElementById('disc-status-bar');
    const cancelBtn = document.getElementById('btn-cancel-discover');
    if (cancelBtn) cancelBtn.classList.toggle('hidden', !st.running);
    ['btn-run-sync-local', 'btn-run-sync-quick', 'btn-run-sync-full'].forEach(id => {
      const btn = document.getElementById(id);
      if (btn) btn.disabled = !!st.running;
    });
    if (bar) {
      if (st.running || st.message || st.error) {
        bar.classList.remove('hidden');
        bar.innerHTML = st.error
          ? `<span style="color:var(--red)"><strong>Error:</strong> ${esc(st.error)}</span>`
          : `<strong>${st.running ? 'Running...' : 'Status:'}</strong> ${esc(st.message || '')}`;
      } else {
        bar.classList.add('hidden');
      }
    }
    if (!st.running && !document.getElementById('settings-modal').classList.contains('hidden')) {
      const syncCfg = await api().GetSyncScheduleConfig();
      if (syncCfg) {
        settingsState.syncSchedule.last_local_run_at = syncCfg.last_local_run_at || 0;
        settingsState.syncSchedule.last_quick_run_at = syncCfg.last_quick_run_at || 0;
        settingsState.syncSchedule.last_full_run_at = syncCfg.last_full_run_at || 0;
        const locEl = document.getElementById('set-sync-local-last');
        const qkEl = document.getElementById('set-sync-quick-last');
        const flEl = document.getElementById('set-sync-full-last');
        if (locEl) locEl.textContent = formatSyncLastRun(settingsState.syncSchedule.last_local_run_at);
        if (qkEl) qkEl.textContent = formatSyncLastRun(settingsState.syncSchedule.last_quick_run_at);
        if (flEl) flEl.textContent = formatSyncLastRun(settingsState.syncSchedule.last_full_run_at);
      }
    }
  } catch {}
}

// --- Message Send Handlers ---
async function approveTaskPermissions(scope) {
  if (!state.currentTaskId) return;
  const tools = document.getElementById('td-perm-input').value.trim();
  if (!tools) {
    toast('Enter at least one tool permission pattern', 'error');
    return;
  }
  try {
    await api().GrantTaskPermissions(state.currentTaskId, tools, scope);
    toast(
      scope === 'project'
        ? 'Permission added to project — task resumed'
        : 'Permission granted for this task — task resumed',
      'ok'
    );
    await openTaskModal(state.currentTaskId);
    refresh();
  } catch (err) {
    toast(`Grant permission failed: ${err}`, 'error');
  }
}

async function denyTaskPermissions() {
  if (!state.currentTaskId) return;
  const tools = document.getElementById('td-perm-input').value.trim();
  const extra = document.getElementById('td-reply-input').value.trim();
  let msg = tools
    ? `Permission denied for: ${tools}. Do not use these tool(s).`
    : 'Permission request denied. Do not use the requested tool(s).';
  if (extra) {
    msg += ` ${extra}`;
  } else {
    msg += ' Proceed with an alternative approach if possible, or block with a specific question.';
  }
  try {
    await api().ReplyToBlockedTask(state.currentTaskId, msg);
    toast('Permission denied — task resumed with guidance', 'ok');
    await openTaskModal(state.currentTaskId);
    refresh();
  } catch (err) {
    toast(`Deny permission failed: ${err}`, 'error');
  }
}

async function checkoutProjectRepo() {
  if (!state.currentTaskId) return;
  const remoteURL = document.getElementById('td-checkout-url').value.trim();
  const destPath = document.getElementById('td-checkout-path').value.trim();
  if (!remoteURL) {
    toast('Enter a repository URL or owner/repo to check out', 'error');
    return;
  }
  const btn = document.getElementById('btn-checkout-repo');
  const prevText = btn.textContent;
  btn.disabled = true;
  btn.textContent = 'Checking out…';
  try {
    await api().CloneProjectRepo(state.currentTaskId, remoteURL, destPath);
    toast('Repository checked out — task resumed', 'ok');
    await openTaskModal(state.currentTaskId);
    refresh();
  } catch (err) {
    toast(`Checkout failed: ${err}`, 'error');
  } finally {
    btn.disabled = false;
    btn.textContent = prevText;
  }
}

async function pickCheckoutFolder() {
  try {
    const dir = await api().PickFolder();
    if (dir) {
      document.getElementById('td-checkout-path').value = dir;
    }
  } catch (err) {
    toast(`Folder picker failed: ${err}`, 'error');
  }
}

async function sendBlockedReply() {
  const input = document.getElementById('td-reply-input');
  const reply = input.value.trim();
  if (!reply || !state.currentTaskId) return;
  try {
    await api().ReplyToBlockedTask(state.currentTaskId, reply);
    toast('Reply sent — task moved back to Ready', 'ok');
    await openTaskModal(state.currentTaskId);
    refresh();
  } catch (err) {
    toast(`Reply failed: ${err}`, 'error');
  }
}

async function sendThreadMessage() {
  const input = document.getElementById('td-msg-input');
  const body = input.value.trim();
  if (!body || !state.currentTaskId) return;
  const prevStatus = state.currentTaskStatus;
  try {
    await api().AddTaskMessage(state.currentTaskId, body);
    input.value = '';
    if (prevStatus === 'blocked' || prevStatus === 'review' || prevStatus === 'failed') {
      toast('Message posted — task moved back to Ready', 'ok');
    }
    await openTaskModal(state.currentTaskId);
    refresh();
  } catch (err) {
    toast(`Message failed: ${err}`, 'error');
  }
}

function wireEnterToSend(el, sendFn) {
  el.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      sendFn();
    }
  });
}

// --- Event Wiring ---
function bindEvents() {
  // Close modals via close buttons
  document.querySelectorAll('[data-close]').forEach(btn => {
    btn.onclick = () => document.getElementById(btn.dataset.close).classList.add('hidden');
  });

  // Close modals on backdrop click
  document.querySelectorAll('.modal-overlay').forEach(overlay => {
    overlay.addEventListener('click', (e) => {
      if (e.target === overlay) overlay.classList.add('hidden');
    });
  });

  // Escape closes only the topmost visible modal
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      const openModals = document.querySelectorAll('.modal-overlay:not(.hidden)');
      if (openModals.length > 0) {
        openModals[openModals.length - 1].classList.add('hidden');
      }
      return;
    }
    const target = e.target;
    const tag = target && target.tagName ? target.tagName.toLowerCase() : '';
    const inEditable = tag === 'input' || tag === 'textarea' || tag === 'select' || (target && target.isContentEditable) || (target && target.closest && target.closest('.xterm'));
    if (inEditable || e.ctrlKey || e.metaKey || e.altKey) return;
    if (document.querySelector('.modal-overlay:not(.hidden)')) return;
    if (e.key === 'n') {
      e.preventDefault();
      openCreateTaskModal();
    } else if (e.key === '/') {
      e.preventDefault();
      document.getElementById('board-search')?.focus();
    } else if (e.key === 'r') {
      e.preventDefault();
      refresh();
    }
  });

  // Tabs (scoped per modal so task modal and settings modal don't collide)
  document.querySelectorAll('#task-modal .modal-tabs .tab').forEach(btn => {
    btn.onclick = () => switchTab(btn.dataset.tab);
  });
  document.querySelectorAll('#settings-tabs .tab').forEach(btn => {
    btn.onclick = () => switchSettingsTab(btn.dataset.stab);
  });

  // Search & quick filters
  document.getElementById('board-search').addEventListener('input', (e) => {
    state.searchQuery = e.target.value;
    renderBoard();
  });
  document.getElementById('btn-filter-needs-me').onclick = (e) => {
    state.needsMeOnly = !state.needsMeOnly;
    e.currentTarget.classList.toggle('toggle-on', state.needsMeOnly);
    renderBoard();
  };
  document.getElementById('btn-filter-starred').onclick = (e) => {
    state.starredOnly = !state.starredOnly;
    e.currentTarget.classList.toggle('toggle-on', state.starredOnly);
    renderBoard();
  };
  document.getElementById('td-star-btn').onclick = () => {
    if (!state.currentTaskId) return;
    const t = state.tasks.find(x => x.id === state.currentTaskId);
    const cur = t ? !!t.starred : document.getElementById('td-star-btn').classList.contains('starred');
    toggleTaskStar(state.currentTaskId, !cur);
  };
  document.getElementById('btn-filter-hide-done').onclick = (e) => {
    state.hideDone = !state.hideDone;
    saveUIPrefs();
    e.currentTarget.classList.toggle('toggle-on', state.hideDone);
    renderBoard();
  };

  // Topbar actions
  document.getElementById('btn-pause').onclick = async () => {
    await api().SetPaused(!state.engine.paused);
    refresh();
  };
  document.getElementById('btn-tick').onclick = async () => {
    await api().TriggerTick();
    toast('Manager tick triggered', 'ok');
  };
  document.getElementById('btn-overview').onclick = openOverviewModal;
  document.getElementById('btn-new-task').onclick = openCreateTaskModal;
  document.getElementById('btn-add-repo').onclick = () => openRepoModal();
  document.getElementById('btn-activity').onclick = () => {
    document.getElementById('activity-drawer').classList.toggle('hidden');
  };
  document.getElementById('btn-close-activity').onclick = () => {
    document.getElementById('activity-drawer').classList.add('hidden');
  };
  document.getElementById('btn-settings').onclick = openSettingsModal;

  // Markdown edit toggles
  document.getElementById('btn-toggle-body-edit').onclick = () => {
    const editing = document.getElementById('td-body').classList.contains('hidden');
    setMdFieldMode('body', editing);
  };
  document.getElementById('btn-toggle-summary-edit').onclick = () => {
    const editing = document.getElementById('td-summary').classList.contains('hidden');
    setMdFieldMode('summary', editing);
  };

  // Create Task
  document.getElementById('btn-create-task-submit').onclick = async () => {
    const parentVal = document.getElementById('ct-parent').value.trim();
    const input = {
      project_slug: document.getElementById('ct-project').value,
      title: document.getElementById('ct-title').value.trim(),
      body: document.getElementById('ct-body').value,
      status: document.getElementById('ct-status').value,
      priority: parseInt(document.getElementById('ct-priority').value, 10),
      parent_id: parentVal || null,
    };
    try {
      await api().CreateTask(input);
      document.getElementById('create-task-modal').classList.add('hidden');
      toast('Task created', 'ok');
      refresh();
    } catch (err) {
      toast(`Create failed: ${err}`, 'error');
    }
  };

  // Auto-save Status, Priority, and Assignee
  document.getElementById('td-status').addEventListener('change', async (e) => {
    if (!state.currentTaskId) return;
    const newStatus = e.target.value;
    if (newStatus === state.currentTaskStatus) return;
    try {
      const updated = await api().UpdateTask(state.currentTaskId, { status: newStatus });
      syncTaskModalStatusUI(updated, { resetReply: false });
      toast(`Status saved → ${newStatus}`, 'ok');
      refresh();
    } catch (err) {
      e.target.value = state.currentTaskStatus || 'triage';
      toast(`Status update failed: ${err}`, 'error');
    }
  });

  document.getElementById('td-priority').addEventListener('change', async (e) => {
    if (!state.currentTaskId) return;
    const newPriority = parseInt(e.target.value, 10);
    try {
      await api().UpdateTask(state.currentTaskId, { priority: newPriority });
      toast(`Priority saved → P${newPriority}`, 'ok');
      refresh();
    } catch (err) {
      toast(`Priority update failed: ${err}`, 'error');
    }
  });

  document.getElementById('td-assignee').addEventListener('change', async (e) => {
    if (!state.currentTaskId) return;
    const newAssignee = e.target.value.trim();
    if (!newAssignee) return;
    try {
      await api().UpdateTask(state.currentTaskId, { assignee: newAssignee });
      toast(`Assignee saved → ${newAssignee}`, 'ok');
      refresh();
    } catch (err) {
      toast(`Assignee update failed: ${err}`, 'error');
    }
  });

  document.getElementById('td-agent-provider').addEventListener('change', async (e) => {
    if (!state.currentTaskId) return;
    const newProv = e.target.value;
    const effortSel = document.getElementById('td-agent-effort');
    if (typeof e.target._syncEffort === 'function') {
      e.target._syncEffort(newProv, effortSel.value);
    }
    const newEffort = document.getElementById('td-agent-effort-wrap').classList.contains('hidden')
      ? ''
      : effortSel.value;
    try {
      await api().UpdateTask(state.currentTaskId, {
        agent_provider: newProv,
        agent_effort: newEffort,
      });
      toast(newProv ? `Agent saved → ${newProv}` : 'Agent reset to default', 'ok');
      refresh();
    } catch (err) {
      toast(`Agent update failed: ${err}`, 'error');
    }
  });

  document.getElementById('td-agent-effort').addEventListener('change', async (e) => {
    if (!state.currentTaskId) return;
    const newEffort = e.target.value;
    const provSel = document.getElementById('td-agent-provider');
    if (typeof provSel._syncEffort === 'function') {
      provSel._syncEffort(provSel.value, newEffort);
    }
    try {
      await api().UpdateTask(state.currentTaskId, { agent_effort: newEffort });
      toast(newEffort ? `Work level saved → ${newEffort}` : 'Work level reset to default', 'ok');
      refresh();
    } catch (err) {
      toast(`Work level update failed: ${err}`, 'error');
    }
  });

  // Save Task
  document.getElementById('btn-save-task').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      const effortHidden = document.getElementById('td-agent-effort-wrap').classList.contains('hidden');
      await api().UpdateTask(state.currentTaskId, {
        title: document.getElementById('td-title').value,
        body: document.getElementById('td-body').value,
        status: document.getElementById('td-status').value,
        priority: parseInt(document.getElementById('td-priority').value, 10),
        assignee: document.getElementById('td-assignee').value,
        agent_provider: document.getElementById('td-agent-provider').value,
        agent_effort: effortHidden ? '' : document.getElementById('td-agent-effort').value,
        summary: document.getElementById('td-summary').value,
        extra_allowed_tools: document.getElementById('td-extra-tools').value,
      });
      toast('Task updated', 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`Update failed: ${err}`, 'error');
    }
  };

  // Stop running worker
  document.getElementById('btn-stop-worker').onclick = async () => {
    if (!state.currentTaskId) return;
    const ok = await api().CancelTaskWorker(state.currentTaskId);
    toast(ok ? 'Stopping worker...' : 'No active worker found for this task', ok ? 'ok' : 'info');
  };

  // Open in Editor / Terminal
  document.getElementById('btn-open-editor').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().OpenInEditor(state.currentTaskId);
    } catch (err) {
      toast(`Open editor failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-open-terminal').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().OpenInTerminal(state.currentTaskId);
    } catch (err) {
      toast(`Open terminal failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-term-launch-agent').onclick = () => {
    if (!state.currentTaskId) return;
    openEmbeddedTerminal(state.currentTaskId, 'agent');
  };
  document.getElementById('btn-term-restart').onclick = () => {
    if (!state.currentTaskId) return;
    openEmbeddedTerminal(state.currentTaskId, 'shell');
  };
  const closeTermRole = async (role) => {
    if (!state.currentTaskId) return;
    try {
      await api().StopTaskTerminal(state.currentTaskId, role);
      termState.activeRoles.delete(role);
      updateTermRoleButtons();
      if (termState.activeRoles.size === 0) {
        showTermEmptyState(true);
      } else if (termState.role === role) {
        setTermStatus('Stopped', false, termState.label || '');
      }
    } catch (err) {
      toast(`Stop ${role} terminal failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-term-close-agent').onclick = () => closeTermRole('agent');
  document.getElementById('btn-term-close-shell').onclick = () => closeTermRole('shell');
  document.getElementById('btn-term-external').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().OpenInTerminal(state.currentTaskId);
    } catch (err) {
      toast(`Open external terminal failed: ${err}`, 'error');
    }
  };

  // Approve & Mark Done
  document.getElementById('btn-approve-done').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().UpdateTask(state.currentTaskId, { status: 'done' });
      toast('Task approved & marked Done', 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`Approve failed: ${err}`, 'error');
    }
  };

  // Move to Waiting on Others
  document.getElementById('btn-move-waiting').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().UpdateTask(state.currentTaskId, { status: 'waiting' });
      toast('Moved to Waiting on Others', 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`Move failed: ${err}`, 'error');
    }
  };

  // Ignore Task (keeps DB row so Discovery never re-adds it)
  document.getElementById('btn-ignore-task').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().UpdateTask(state.currentTaskId, { status: 'ignored' });
      document.getElementById('task-modal').classList.add('hidden');
      toast('Task ignored (won\'t be re-discovered)', 'ok');
      refresh();
    } catch (err) {
      toast(`Ignore failed: ${err}`, 'error');
    }
  };

  // Delete Task
  document.getElementById('btn-delete-task').onclick = async () => {
    if (!state.currentTaskId) return;
    const taskId = state.currentTaskId;
    if (!window.confirm(`Delete task ${taskId}? This cannot be undone.`)) return;
    try {
      await api().DeleteTask(taskId);
      document.getElementById('task-modal').classList.add('hidden');
      toast('Task deleted', 'ok');
      refresh();
    } catch (err) {
      toast(`Delete failed: ${err}`, 'error');
    }
  };

  // Reply / Message (Enter sends, Shift+Enter newline)
  document.getElementById('btn-send-reply').onclick = sendBlockedReply;
  document.getElementById('btn-add-msg').onclick = sendThreadMessage;
  wireEnterToSend(document.getElementById('td-reply-input'), sendBlockedReply);
  document.getElementById('btn-approve-perm-task').onclick = () => approveTaskPermissions('task');
  document.getElementById('btn-approve-perm-project').onclick = () => approveTaskPermissions('project');
  document.getElementById('btn-deny-perm').onclick = () => denyTaskPermissions();
  document.getElementById('btn-checkout-repo').onclick = () => checkoutProjectRepo();
  document.getElementById('btn-checkout-pick').onclick = () => pickCheckoutFolder();
  wireEnterToSend(document.getElementById('td-msg-input'), sendThreadMessage);

  // Diff & Merge
  document.getElementById('btn-diff-mode').onclick = () => {
    state.diffMode = state.diffMode === 'split' ? 'unified' : 'split';
    saveUIPrefs();
    renderDiffView();
  };
  document.getElementById('btn-refresh-diff').onclick = () => state.currentTaskId && loadDiff(state.currentTaskId);
  document.getElementById('btn-run-checks')?.addEventListener('click', async () => {
    if (!state.currentTaskId) return;
    const btn = document.getElementById('btn-run-checks');
    btn.disabled = true;
    btn.textContent = 'Running...';
    try {
      const res = await api().RunProjectVerify(state.currentTaskId);
      toast(res.passed ? `Checks passed (${res.command})` : `Checks failed (${res.command})`, res.passed ? 'ok' : 'error');
      const view = document.getElementById('td-wt-status');
      if (view && res.output) {
        view.className = res.passed ? 'wt-status-bar clean' : 'wt-status-bar';
        view.innerHTML = `<strong>${res.passed ? 'PASS' : 'FAIL'}:</strong> <code>${esc(res.command)}</code><pre class="code-view" style="max-height:160px;margin-top:6px;">${esc(res.output)}</pre>`;
      }
    } catch (err) {
      toast(`Verify failed: ${err}`, 'error');
    } finally {
      btn.disabled = false;
      btn.textContent = 'Run Checks';
    }
  });
  document.getElementById('ct-template')?.addEventListener('change', (e) => {
    const tpl = state.templates.find(x => x.id === e.target.value);
    if (!tpl) return;
    const titleEl = document.getElementById('ct-title');
    if (tpl.title_prefix && !titleEl.value.startsWith(tpl.title_prefix)) {
      titleEl.value = tpl.title_prefix + titleEl.value;
    }
    document.getElementById('ct-body').value = tpl.body || '';
    if (tpl.priority >= 1 && tpl.priority <= 4) {
      document.getElementById('ct-priority').value = String(tpl.priority);
    }
  });
  document.getElementById('btn-bulk-clear')?.addEventListener('click', () => {
    state.selectedTasks.clear();
    updateBulkBar();
    renderBoard();
  });
  const runBulk = async (label, fn) => {
    const ids = Array.from(state.selectedTasks);
    if (ids.length === 0) return;
    for (const id of ids) {
      try { await fn(id); } catch (err) { toast(`${label} ${id} failed: ${err}`, 'error'); }
    }
    state.selectedTasks.clear();
    updateBulkBar();
    refresh();
  };
  document.getElementById('btn-bulk-ready')?.addEventListener('click', () => {
    runBulk('Move', (id) => api().UpdateTask(id, { status: 'ready' }));
  });
  document.getElementById('btn-bulk-ignore')?.addEventListener('click', () => {
    runBulk('Ignore', (id) => api().UpdateTask(id, { status: 'ignored' }));
  });
  document.getElementById('btn-bulk-delete')?.addEventListener('click', () => {
    const n = state.selectedTasks.size;
    if (n === 0 || !window.confirm(`Delete ${n} selected task(s)? This cannot be undone.`)) return;
    runBulk('Delete', (id) => api().DeleteTask(id));
  });
  document.getElementById('btn-refresh-log').onclick = () => {
    if (!state.currentTaskId) return;
    const sel = document.getElementById('td-log-attempt');
    const attempt = sel && !sel.classList.contains('hidden') ? parseInt(sel.value, 10) || 0 : 0;
    loadLog(state.currentTaskId, attempt);
  };
  document.getElementById('td-log-attempt').addEventListener('change', (e) => {
    if (!state.currentTaskId) return;
    const attempt = parseInt(e.target.value, 10) || 0;
    loadLog(state.currentTaskId, attempt);
  });
  document.getElementById('btn-reset-attempts').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      await api().ResetTaskAttempts(state.currentTaskId);
      toast('Attempts reset to 0', 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`Reset attempts failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-commit-changes').onclick = async () => {
    if (!state.currentTaskId) return;
    const msg = document.getElementById('td-commit-msg').value.trim();
    if (!msg) {
      toast('Enter a commit message first.', 'error');
      return;
    }
    try {
      const out = await api().CommitTaskChanges(state.currentTaskId, msg);
      toast(`Committed: ${out}`, 'ok');
      document.getElementById('td-commit-msg').value = '';
      await loadDiff(state.currentTaskId);
    } catch (err) {
      toast(`Commit failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-push-pr').onclick = () => {
    if (!state.currentTaskId) return;
    document.getElementById('pr-title').value = state.currentTaskTitle || '';
    document.getElementById('pr-body').value = document.getElementById('td-summary')?.value || '';
    document.getElementById('pr-draft').checked = false;
    document.getElementById('pr-modal').classList.remove('hidden');
  };
  document.getElementById('btn-pr-submit').onclick = async () => {
    if (!state.currentTaskId) return;
    const title = document.getElementById('pr-title').value.trim() || state.currentTaskTitle;
    const body = document.getElementById('pr-body').value;
    const draft = !!document.getElementById('pr-draft').checked;
    const btn = document.getElementById('btn-pr-submit');
    btn.disabled = true;
    try {
      const out = await api().PushAndCreatePRWithDraft(state.currentTaskId, title, body, draft);
      document.getElementById('pr-modal').classList.add('hidden');
      toast(out, 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`PR failed: ${err}`, 'error');
    } finally {
      btn.disabled = false;
    }
  };
  document.getElementById('btn-merge-task').onclick = async () => {
    if (!state.currentTaskId) return;
    const strategy = document.getElementById('td-merge-strategy')?.value || 'merge';
    try {
      const out = await api().MergeTaskWithStrategy(state.currentTaskId, strategy);
      toast(`Merged (${strategy}) & marked done! ${out}`, 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`Merge failed: ${err}`, 'error');
    }
  };

  // Repo Folder Picker & Save
  document.getElementById('btn-pick-folder').onclick = async () => {
    try {
      const dir = await api().PickFolder();
      if (dir) {
        document.getElementById('rp-path').value = dir;
        if (!document.getElementById('rp-name').value) {
          const parts = dir.replace(/\\/g, '/').split('/').filter(Boolean);
          document.getElementById('rp-name').value = parts[parts.length - 1] || '';
        }
        const branch = await api().DetectBaseBranch(dir);
        if (branch) document.getElementById('rp-branch').value = branch;
      }
    } catch (err) {
      toast(`Folder dialog error: ${err}`, 'error');
    }
  };

  document.getElementById('btn-save-repo').onclick = async () => {
    try {
      if (state.editingRepoSlug) {
        await api().UpdateProject(state.editingRepoSlug, {
          name: document.getElementById('rp-name').value,
          base_branch: document.getElementById('rp-branch').value,
          allowed_tools: document.getElementById('rp-tools').value,
          verify_cmd: (document.getElementById('rp-verify-cmd')?.value || '').trim(),
          active: document.getElementById('rp-active').checked,
        });
        toast('Repository updated', 'ok');
      } else {
        await api().AddProject({
          repo_path: document.getElementById('rp-path').value.trim(),
          name: document.getElementById('rp-name').value.trim(),
          base_branch: document.getElementById('rp-branch').value.trim(),
          allowed_tools: document.getElementById('rp-tools').value.trim(),
          verify_cmd: (document.getElementById('rp-verify-cmd')?.value || '').trim(),
          active: document.getElementById('rp-active').checked,
        });
        toast('Repository added', 'ok');
      }
      document.getElementById('repo-modal').classList.add('hidden');
      refresh();
    } catch (err) {
      toast(`Save repo failed: ${err}`, 'error');
    }
  };

  document.getElementById('btn-delete-repo').onclick = async () => {
    if (!state.editingRepoSlug) return;
    const slug = state.editingRepoSlug;
    if (!window.confirm(`Remove repository "${slug}" and cascade-delete all of its tasks from kabanx? (Files on disk will not be touched.)`)) return;
    try {
      await api().DeleteProject(slug);
      if (state.filterProject === slug) state.filterProject = '';
      document.getElementById('repo-modal').classList.add('hidden');
      toast('Repository removed', 'ok');
      refresh();
    } catch (err) {
      toast(`Remove repo failed: ${err}`, 'error');
    }
  };

  // Dynamically refresh model dropdown & default badge when AI provider changes
  document.getElementById('set-worker-provider').addEventListener('change', (e) => {
    settingsState.defaultProvider = e.target.value || 'claude';
    settingsState.disabledProviders.delete(settingsState.defaultProvider);
    renderSettingsAgentsList();
    refreshModelDropdown(settingsState.defaultProvider, '');
  });

  // Settings
  document.getElementById('btn-mcp-add').onclick = () => openMCPEditor(-1);
  document.getElementById('btn-mcp-cancel').onclick = () => document.getElementById('set-mcp-editor').classList.add('hidden');
  document.getElementById('btn-mcp-apply').onclick = applyMCPEditor;
  document.getElementById('mcp-ed-transport').addEventListener('change', toggleMCPEditorTransport);
  document.querySelectorAll('[data-reset-perm]').forEach(btn => {
    btn.onclick = () => {
      const role = btn.dataset.resetPerm;
      const el = document.getElementById(`set-perm-${role}`);
      if (el) el.value = settingsState.defaultPerms[role] || '';
    };
  });
  document.querySelectorAll('[data-reset-prompt]').forEach(btn => {
    btn.onclick = () => {
      const role = btn.dataset.resetPrompt;
      const el = document.getElementById(`set-prompt-${role}`);
      if (el) el.value = settingsState.defaultPrompts[role] || '';
    };
  });
  document.getElementById('btn-save-settings').onclick = async () => {
    const n = parseInt(document.getElementById('set-max-workers').value, 10) || 3;
    try {
      await api().SetMaxWorkers(n);
      const defaultProv = document.getElementById('set-worker-provider').value || settingsState.defaultProvider || 'claude';
      settingsState.disabledProviders.delete(defaultProv);
      await api().SaveAIConfig({
        worker_provider: defaultProv,
        worker_model: document.getElementById('set-worker-model').value.trim(),
        manager_provider: document.getElementById('set-manager-provider').value,
        manager_model: (document.getElementById('set-manager-model')?.value || '').trim(),
        discover_provider: document.getElementById('set-discover-provider').value,
        discover_model: (document.getElementById('set-discover-model')?.value || '').trim(),
        disabled_providers: Array.from(settingsState.disabledProviders),
      });
      await api().SaveRoleToolPermissions({
        worker: document.getElementById('set-perm-worker').value.trim(),
        manager: document.getElementById('set-perm-manager').value.trim(),
        discovery: document.getElementById('set-perm-discovery').value.trim(),
      });
      await api().SavePromptConfig({
        worker: document.getElementById('set-prompt-worker').value,
        manager: document.getElementById('set-prompt-manager').value,
        discovery: document.getElementById('set-prompt-discovery').value,
      });
      await api().SaveDiscoveryConfig(collectDiscoverCfg());
      await api().SaveSyncScheduleConfig(collectSyncScheduleCfg());
      const syncResults = await api().SaveMCPConfig({
        servers: settingsState.mcpServers,
      });
      const synced = (syncResults || []).filter(r => r.synced).map(r => r.name);
      const errs = (syncResults || []).filter(r => r.error).map(r => `${r.name}: ${r.error}`);
      document.getElementById('settings-modal').classList.add('hidden');
      if (errs.length > 0) {
        toast(`Settings saved, MCP sync issues: ${errs.join('; ')}`, 'error');
      } else if (synced.length > 0) {
        toast(`Settings saved (MCP synced: ${synced.join(', ')})`, 'ok');
      } else {
        toast('Settings saved', 'ok');
      }
      refresh();
    } catch (err) {
      toast(`Save settings failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-install-autostart').onclick = async () => {
    try {
      const files = await api().InstallAutostart();
      toast(`Autostart installed: ${(files || []).join(', ')}`, 'ok');
    } catch (err) {
      toast(`Autostart failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-prune-worktrees')?.addEventListener('click', async () => {
    try {
      const n = await api().PruneOrphanWorktrees();
      toast(n > 0 ? `Pruned ${n} clean orphan worktree(s)` : 'No clean orphan worktrees to prune', 'ok');
      await renderWorktreesDiagnostics();
    } catch (err) {
      toast(`Prune failed: ${err}`, 'error');
    }
  });

  // Sync Schedules tab
  document.getElementById('btn-sync-custom-add').onclick = () => openCustomSyncEditor(-1);
  document.getElementById('btn-sync-custom-cancel').onclick = () => {
    document.getElementById('set-sync-custom-editor').classList.add('hidden');
  };
  document.getElementById('btn-sync-custom-apply').onclick = () => applyCustomSyncEditor();
  document.getElementById('btn-run-sync-local').onclick = async () => {
    try {
      await api().SaveDiscoveryConfig(collectDiscoverCfg());
      await api().StartLocalSync();
      toast('Local Sync started', 'ok');
      updateDiscoverStatusUI();
    } catch (err) {
      toast(`Local Sync failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-run-sync-quick').onclick = async () => {
    try {
      await api().SaveDiscoveryConfig(collectDiscoverCfg());
      await api().StartQuickGitHubSync();
      toast('Quick GitHub Sync started', 'ok');
      updateDiscoverStatusUI();
    } catch (err) {
      toast(`Quick GitHub Sync failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-run-sync-full').onclick = async () => {
    try {
      const cfg = collectDiscoverCfg();
      await api().SaveDiscoveryConfig(cfg);
      await api().StartDiscovery(cfg);
      toast('Full GitHub Sync started', 'ok');
      updateDiscoverStatusUI();
    } catch (err) {
      toast(`Full GitHub Sync failed: ${err}`, 'error');
    }
  };

  // Discovery sources & logs (in Settings -> Discovery / Sync tab)
  document.getElementById('btn-add-ws-dir').onclick = async () => {
    try {
      const dir = await api().PickFolder();
      if (dir && !discoverCfg.workspace_dirs.includes(dir)) {
        discoverCfg.workspace_dirs.push(dir);
        renderDiscoverDirs();
      }
    } catch (err) {
      toast(`Folder dialog error: ${err}`, 'error');
    }
  };
  document.getElementById('btn-add-docs-dir').onclick = async () => {
    try {
      const dir = await api().PickFolder();
      if (dir && !discoverCfg.docs_dirs.includes(dir)) {
        discoverCfg.docs_dirs.push(dir);
        renderDiscoverDirs();
      }
    } catch (err) {
      toast(`Folder dialog error: ${err}`, 'error');
    }
  };
  document.getElementById('btn-cancel-discover').onclick = async () => {
    await api().CancelDiscovery();
    toast('Cancelling discovery...', 'info');
  };
  document.getElementById('btn-view-disc-log').onclick = async () => {
    const view = document.getElementById('disc-log-view');
    view.classList.toggle('hidden');
    if (!view.classList.contains('hidden')) {
      try {
        const log = await api().GetDiscoveryLog();
        view.textContent = log || 'No discovery log recorded yet.';
      } catch (err) {
        view.textContent = `Log error: ${err}`;
      }
    }
  };
  document.getElementById('repo-select').addEventListener('change', (e) => {
    state.filterProject = e.target.value;
    saveUIPrefs();
    refresh();
  });
  document.getElementById('btn-edit-selected-repo').onclick = () => {
    const p = state.projects.find(x => x.slug === state.filterProject);
    if (p) openRepoModal(p);
  };
  document.querySelectorAll('#prio-pills .prio-pill').forEach(btn => {
    btn.onclick = () => {
      state.filterPriority = parseInt(btn.dataset.prio, 10) || 0;
      document.querySelectorAll('#prio-pills .prio-pill').forEach(b => b.classList.toggle('active', b === btn));
      renderBoard();
    };
  });

  document.getElementById('btn-gen-ai-brief').onclick = async (e) => {
    const btn = e.currentTarget;
    const box = document.getElementById('ov-ai-brief');
    btn.disabled = true;
    btn.textContent = 'Generating...';
    box.classList.remove('hidden');
    box.innerHTML = '<div class="meta-text">Generating AI board brief...</div>';
    try {
      const md = await api().GenerateAIBrief();
      state.lastAIBrief = md;
      box.innerHTML = renderMarkdown(md);
    } catch (err) {
      box.innerHTML = `<div style="color:var(--red)">Failed to generate AI brief: ${esc(err)}</div>`;
    } finally {
      btn.disabled = false;
      btn.textContent = 'Generate AI Brief';
    }
  };
}

function subscribeRuntimeEvents() {
  if (window.runtime && window.runtime.EventsOn) {
    window.runtime.EventsOn('board:updated', () => refresh());
    window.runtime.EventsOn('engine:status', () => refresh());
    window.runtime.EventsOn('discover:status', () => updateDiscoverStatusUI());
    window.runtime.EventsOn('worker:log', () => {
      if (state.currentTaskId && document.getElementById('tab-log').classList.contains('active')) {
        loadLog(state.currentTaskId);
      }
    });
    window.runtime.EventsOn('term:started', (ev) => {
      if (!ev || ev.task_id !== state.currentTaskId) return;
      if ((ev.role || 'shell') !== termState.role) return;
      if (document.getElementById('tab-terminal')?.classList.contains('active')) {
        openEmbeddedTerminal(ev.task_id, ev.role || 'agent');
      }
    });
    window.runtime.EventsOn('term:output', (ev) => {
      if (!ev || !termState.term) return;
      if (ev.task_id !== state.currentTaskId) return;
      if ((ev.role || 'shell') !== termState.role) return;
      if (!document.getElementById('tab-terminal')?.classList.contains('active')) return;
      termState.term.write(decodeBase64Bytes(ev.data_b64));
    });
    window.runtime.EventsOn('term:exit', (ev) => {
      if (!ev || ev.task_id !== state.currentTaskId) return;
      const evRole = ev.role || 'shell';
      termState.activeRoles.delete(evRole);
      updateTermRoleButtons();
      if (evRole !== termState.role) return;
      setTermStatus(`Exited (${ev.exit_code ?? 0})`, false, termState.label || '');
      if (termState.term && document.getElementById('tab-terminal')?.classList.contains('active')) {
        termState.term.writeln(`\r\n[kabanx] Session exited (code ${ev.exit_code ?? 0}). Click Agent or Shell to start a new one.`);
      }
    });
  }
}

const UI_PREFS_KEY = 'kabanx.uiPrefs';

function loadUIPrefs() {
  try {
    const raw = localStorage.getItem(UI_PREFS_KEY);
    if (!raw) return;
    const prefs = JSON.parse(raw);
    if (typeof prefs.hideDone === 'boolean') state.hideDone = prefs.hideDone;
    if (prefs.diffMode === 'split' || prefs.diffMode === 'unified') state.diffMode = prefs.diffMode;
    if (typeof prefs.filterProject === 'string') state.filterProject = prefs.filterProject;
    if (Array.isArray(prefs.collapsedCols)) {
      state.collapsedCols = new Set(prefs.collapsedCols);
    }
  } catch {}
}

function saveUIPrefs() {
  try {
    localStorage.setItem(UI_PREFS_KEY, JSON.stringify({
      hideDone: state.hideDone,
      diffMode: state.diffMode,
      filterProject: state.filterProject,
      collapsedCols: Array.from(state.collapsedCols),
    }));
  } catch {}
}

document.addEventListener('DOMContentLoaded', () => {
  loadUIPrefs();
  initTerminal({ api, state, toast });
  const hideDoneBtn = document.getElementById('btn-filter-hide-done');
  if (hideDoneBtn) hideDoneBtn.classList.toggle('toggle-on', state.hideDone);
  bindEvents();
  subscribeRuntimeEvents();
  refresh();
  setInterval(refreshRelativeTimes, 30000);
});
