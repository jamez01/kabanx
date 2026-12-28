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

function esc(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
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

// --- Safe Lightweight Markdown Renderer ---
function renderInlineMd(text) {
  let s = esc(text);
  // Inline code first
  const codes = [];
  s = s.replace(/`([^`]+)`/g, (_, code) => {
    const idx = codes.length;
    codes.push(`<code>${code}</code>`);
    return `\u0000CODE${idx}\u0000`;
  });
  // Links [label](url)
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>');
  // Bold & italic
  s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  s = s.replace(/__([^_]+)__/g, '<strong>$1</strong>');
  s = s.replace(/(^|[^\*])\*([^*]+)\*/g, '$1<em>$2</em>');
  // Restore code spans
  s = s.replace(/\u0000CODE(\d+)\u0000/g, (_, idx) => codes[Number(idx)]);
  return s;
}

function renderMarkdown(src) {
  if (!src || !String(src).trim()) return '';
  const lines = String(src).replace(/\r\n/g, '\n').split('\n');
  let html = '';
  let inCode = false;
  let codeBuf = [];
  let listType = null; // 'ul' | 'ol'

  const closeList = () => {
    if (listType) {
      html += `</${listType}>`;
      listType = null;
    }
  };

  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i];
    if (raw.trim().startsWith('```')) {
      if (inCode) {
        html += `<pre><code>${esc(codeBuf.join('\n'))}</code></pre>`;
        codeBuf = [];
        inCode = false;
      } else {
        closeList();
        inCode = true;
      }
      continue;
    }
    if (inCode) {
      codeBuf.push(raw);
      continue;
    }

    const line = raw.trim();
    if (!line) {
      closeList();
      continue;
    }

    const hMatch = raw.match(/^(#{1,4})\s+(.*)$/);
    if (hMatch) {
      closeList();
      const lvl = hMatch[1].length;
      html += `<h${lvl}>${renderInlineMd(hMatch[2])}</h${lvl}>`;
      continue;
    }

    if (raw.match(/^\s*>\s?/)) {
      closeList();
      html += `<blockquote>${renderInlineMd(raw.replace(/^\s*>\s?/, ''))}</blockquote>`;
      continue;
    }

    const ulMatch = raw.match(/^\s*[-*]\s+(.*)$/);
    if (ulMatch) {
      if (listType !== 'ul') {
        closeList();
        html += '<ul>';
        listType = 'ul';
      }
      let item = ulMatch[1];
      const chk = item.match(/^\[([ xX])\]\s+(.*)$/);
      if (chk) {
        const checked = chk[1].toLowerCase() === 'x' ? 'checked' : '';
        html += `<li><input type="checkbox" class="md-inline-check" ${checked} disabled />${renderInlineMd(chk[2])}</li>`;
      } else {
        html += `<li>${renderInlineMd(item)}</li>`;
      }
      continue;
    }

    const olMatch = raw.match(/^\s*\d+\.\s+(.*)$/);
    if (olMatch) {
      if (listType !== 'ol') {
        closeList();
        html += '<ol>';
        listType = 'ol';
      }
      html += `<li>${renderInlineMd(olMatch[1])}</li>`;
      continue;
    }

    closeList();
    html += `<p>${renderInlineMd(raw)}</p>`;
  }

  if (inCode) {
    html += `<pre><code>${esc(codeBuf.join('\n'))}</code></pre>`;
  }
  closeList();
  return html;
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

// --- Per-file Side-by-Side Diff Parser & Renderer ---
const LOCKFILE_RE = /(?:^|\/)(?:\.terraform\.lock\.hcl|package-lock\.json|pnpm-lock\.yaml|yarn\.lock|go\.sum|Cargo\.lock|mix\.lock|Gemfile\.lock|poetry\.lock)$/i;

function parseUnifiedDiff(diffText) {
  const files = [];
  if (!diffText || !diffText.trim()) return files;

  const lines = diffText.split('\n');
  let curFile = null;
  let curHunk = null;

  for (const line of lines) {
    if (line.startsWith('diff --git ')) {
      const m = line.match(/^diff --git a\/(.+?) b\/(.+)$/);
      const p = m ? m[2] : line.replace('diff --git ', '');
      curFile = {
        path: p,
        adds: 0,
        dels: 0,
        isNew: false,
        isDeleted: false,
        isLock: LOCKFILE_RE.test(p),
        hunks: [],
      };
      files.push(curFile);
      curHunk = null;
      continue;
    }
    if (!curFile) continue;
    if (line.startsWith('new file mode')) {
      curFile.isNew = true;
      continue;
    }
    if (line.startsWith('deleted file mode')) {
      curFile.isDeleted = true;
      continue;
    }
    if (line.startsWith('index ') || line.startsWith('--- ') || line.startsWith('+++ ')) {
      continue;
    }
    if (line.startsWith('@@ ')) {
      const m = line.match(/@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
      const oldStart = m ? parseInt(m[1], 10) : 1;
      const newStart = m ? parseInt(m[2], 10) : 1;
      curHunk = { header: line, oldStart, newStart, lines: [] };
      curFile.hunks.push(curHunk);
      continue;
    }
    if (!curHunk) continue;
    if (line.startsWith('+')) {
      curFile.adds++;
      curHunk.lines.push({ type: 'add', text: line.slice(1) });
    } else if (line.startsWith('-')) {
      curFile.dels++;
      curHunk.lines.push({ type: 'del', text: line.slice(1) });
    } else if (line.startsWith(' ')) {
      curHunk.lines.push({ type: 'ctx', text: line.slice(1) });
    } else if (line.startsWith('\\')) {
      curHunk.lines.push({ type: 'note', text: line });
    }
  }
  for (const f of files) {
    if (!f.isNew && f.dels === 0 && f.hunks.length === 1 && f.hunks[0].oldStart === 0) {
      f.isNew = true;
    }
  }
  return files;
}

function buildSplitRows(hunk) {
  const rows = [];
  let oldLn = hunk.oldStart;
  let newLn = hunk.newStart;
  const lines = hunk.lines;
  let i = 0;
  while (i < lines.length) {
    const l = lines[i];
    if (l.type === 'ctx') {
      rows.push({
        oldLn: oldLn++, oldText: l.text, oldCls: '',
        newLn: newLn++, newText: l.text, newCls: '',
      });
      i++;
    } else if (l.type === 'del' || l.type === 'add') {
      const dels = [];
      const adds = [];
      while (i < lines.length && (lines[i].type === 'del' || lines[i].type === 'add')) {
        if (lines[i].type === 'del') dels.push(lines[i].text);
        else adds.push(lines[i].text);
        i++;
      }
      const max = Math.max(dels.length, adds.length);
      for (let k = 0; k < max; k++) {
        rows.push({
          oldLn: k < dels.length ? oldLn++ : '',
          oldText: k < dels.length ? dels[k] : '',
          oldCls: k < dels.length ? 'code-del' : 'code-empty',
          newLn: k < adds.length ? newLn++ : '',
          newText: k < adds.length ? adds[k] : '',
          newCls: k < adds.length ? 'code-add' : 'code-empty',
        });
      }
    } else {
      i++;
    }
  }
  return rows;
}

// --- Lightweight Syntax Highlighter (zero-dependency, HTML-escaped first) ---
const HL_KEYWORDS = {
  hcl: 'resource|data|variable|output|module|provider|terraform|locals|backend|required_providers|required_version|for_each|count|depends_on|lifecycle|dynamic|content|true|false|null|for|in|if',
  go: 'package|import|func|return|type|struct|interface|var|const|if|else|for|range|switch|case|default|defer|go|chan|select|map|make|new|nil|true|false|error|err',
  elixir: 'defmodule|defp|defmacro|def|do|end|if|else|elsif|unless|case|cond|with|when|fn|true|false|nil|alias|import|use|require|try|rescue|after|raise|and|or|not|in',
  js: 'const|let|var|function|return|if|else|for|while|switch|case|default|try|catch|finally|throw|new|class|extends|import|export|from|async|await|true|false|null|undefined|this',
  python: 'def|class|return|if|elif|else|for|while|in|is|not|and|or|import|from|as|try|except|finally|raise|with|lambda|pass|True|False|None|async|await',
  ruby: 'def|class|module|end|do|if|elsif|else|unless|case|when|while|until|for|return|require|include|attr_accessor|attr_reader|true|false|nil|self|begin|rescue|ensure',
  sh: 'if|then|else|elif|fi|for|do|done|while|case|esac|function|return|export|local|echo|exit|true|false',
  yaml: 'true|false|null|yes|no|on|off',
  sql: 'SELECT|FROM|WHERE|INSERT|INTO|VALUES|UPDATE|SET|DELETE|CREATE|TABLE|ALTER|DROP|INDEX|JOIN|LEFT|RIGHT|INNER|ON|AND|OR|NOT|NULL|PRIMARY|KEY|REFERENCES|ORDER|BY|GROUP|LIMIT|AS|IF|EXISTS',
};

function detectLang(filePath) {
  const lower = (filePath || '').toLowerCase();
  if (/\.(tf|tfvars|hcl)$/.test(lower)) return 'hcl';
  if (/\.go$/.test(lower)) return 'go';
  if (/\.(ex|exs)$/.test(lower)) return 'elixir';
  if (/\.(js|jsx|mjs|cjs|ts|tsx)$/.test(lower)) return 'js';
  if (/\.py$/.test(lower)) return 'python';
  if (/\.(rb|rake)$/.test(lower)) return 'ruby';
  if (/\.(sh|bash|zsh)$/.test(lower)) return 'sh';
  if (/\.(yml|yaml)$/.test(lower)) return 'yaml';
  if (/\.json$/.test(lower)) return 'json';
  if (/\.sql$/.test(lower)) return 'sql';
  return '';
}

function highlightLine(raw, lang) {
  if (!raw || !lang) return esc(raw);
  const src = esc(raw);
  // Protect comments first so we don't highlight inside them.
  const tokens = [];
  const stash = (cls, text) => {
    const idx = tokens.length;
    tokens.push(`<span class="${cls}">${text}</span>`);
    return `\u0000HL${idx}\u0000`;
  };

  let out = src;
  // Comments
  if (lang === 'go' || lang === 'js') {
    out = out.replace(/(\/\/.*)$/, (_, m) => stash('tok-cmt', m));
  } else if (lang === 'sql') {
    out = out.replace(/(--.*)$/, (_, m) => stash('tok-cmt', m));
  } else {
    out = out.replace(/(#.*)$/, (_, m) => stash('tok-cmt', m));
  }
  // Strings (HTML-escaped double quotes are &quot;, single quotes remain ')
  out = out.replace(/(&quot;(?:\\.|(?!&quot;).)*&quot;|'(?:\\.|[^'\\])*')/g, (_, m) => stash('tok-str', m));

  // JSON keys
  if (lang === 'json') {
    out = out.replace(/\u0000HL(\d+)\u0000(\s*:)/g, (full, idx, colon) => {
      if (tokens[idx].includes('tok-str')) {
        tokens[idx] = tokens[idx].replace('tok-str', 'tok-key');
      }
      return `\u0000HL${idx}\u0000${colon}`;
    });
  } else {
    const kw = HL_KEYWORDS[lang];
    if (kw) {
      const flags = lang === 'sql' ? 'gi' : 'g';
      out = out.replace(new RegExp(`\\b(${kw})\\b`, flags), '<span class="tok-kw">$1</span>');
    }
    // Numbers
    out = out.replace(/\b(\d+(?:\.\d+)?)\b/g, '<span class="tok-num">$1</span>');
    // HCL / YAML attribute keys at start of line
    if (lang === 'hcl' || lang === 'yaml') {
      out = out.replace(/^(\s*)([A-Za-z_][A-Za-z0-9_.-]*)(\s*[:=])/, '$1<span class="tok-key">$2</span>$3');
    }
  }

  // Restore stashed comments and strings
  out = out.replace(/\u0000HL(\d+)\u0000/g, (_, idx) => tokens[Number(idx)]);
  return out;
}

function splitFilePath(fullPath) {
  const idx = fullPath.lastIndexOf('/');
  if (idx < 0) return { dir: '', name: fullPath };
  return { dir: fullPath.slice(0, idx + 1), name: fullPath.slice(idx + 1) };
}

function renderDiffView() {
  const container = document.getElementById('td-diff-view');
  const modeBtn = document.getElementById('btn-diff-mode');
  modeBtn.textContent = state.diffMode === 'split' ? 'Unified View' : 'Side-by-Side View';

  const diffText = state.lastDiffText;
  if (!diffText || !diffText.trim()) {
    container.innerHTML = '<div class="meta-text" style="padding:16px;">No diff yet (no worktree or no changes).</div>';
    return;
  }

  const untrackedIdx = diffText.indexOf('--- Untracked files ---');
  let mainDiff = diffText;
  let untrackedText = '';
  if (untrackedIdx >= 0) {
    mainDiff = diffText.slice(0, untrackedIdx).trim();
    untrackedText = diffText.slice(untrackedIdx).trim();
  }

  const files = parseUnifiedDiff(mainDiff);
  if (files.length === 0 && !untrackedText) {
    container.innerHTML = `<pre class="code-view" style="flex:1;max-height:none;border:none;">${esc(diffText)}</pre>`;
    return;
  }

  // Add untracked summary as a pseudo-file entry if present
  if (untrackedText) {
    files.push({
      path: '(untracked files)',
      adds: 0,
      dels: 0,
      isNew: false,
      isDeleted: false,
      isLock: false,
      isUntracked: true,
      rawText: untrackedText,
      hunks: [],
    });
  }

  if (state.selectedDiffFile < 0 || state.selectedDiffFile >= files.length) {
    const firstNonLock = files.findIndex(f => !f.isLock);
    state.selectedDiffFile = firstNonLock >= 0 ? firstNonLock : 0;
  }

  const totalAdd = files.reduce((s, f) => s + f.adds, 0);
  const totalDel = files.reduce((s, f) => s + f.dels, 0);

  container.innerHTML = '';

  // Left sidebar: file browser
  const sidebar = document.createElement('div');
  sidebar.className = 'diff-sidebar';
  const sbHdr = document.createElement('div');
  sbHdr.className = 'diff-sidebar-header';
  sbHdr.innerHTML = `<strong>${files.length}</strong> file${files.length === 1 ? '' : 's'} · <span class="stat-add">+${totalAdd}</span> <span class="stat-del">-${totalDel}</span>`;
  sidebar.appendChild(sbHdr);

  const listEl = document.createElement('div');
  listEl.className = 'diff-file-list';
  files.forEach((f, idx) => {
    const item = document.createElement('div');
    item.className = `diff-file-item ${idx === state.selectedDiffFile ? 'active' : ''}`;
    const { dir, name } = splitFilePath(f.path);
    const badges = [
      f.isNew ? '<span class="diff-badge new">NEW</span>' : '',
      f.isDeleted ? '<span class="diff-badge del">DEL</span>' : '',
      f.isLock ? '<span class="diff-badge lock">LOCK</span>' : '',
    ].filter(Boolean).join('');
    item.title = f.path;
    item.innerHTML = `
      <div class="diff-file-item-name">${esc(name)}</div>
      ${dir ? `<div class="diff-file-item-dir">${esc(dir)}</div>` : ''}
      <div class="diff-file-item-meta">
        ${f.adds ? `<span class="stat-add">+${f.adds}</span>` : ''}
        ${f.dels ? `<span class="stat-del">-${f.dels}</span>` : ''}
        ${badges}
      </div>
    `;
    item.onclick = () => {
      state.selectedDiffFile = idx;
      renderDiffView();
    };
    listEl.appendChild(item);
  });
  sidebar.appendChild(listEl);

  // Right pane: selected file diff
  const f = files[state.selectedDiffFile];
  const pane = document.createElement('div');
  pane.className = 'diff-pane';

  const paneHdr = document.createElement('div');
  paneHdr.className = 'diff-pane-header';
  const hdrBadges = [
    f.isNew ? '<span class="diff-badge new">NEW</span>' : '',
    f.isDeleted ? '<span class="diff-badge del">DEL</span>' : '',
    f.isLock ? '<span class="diff-badge lock">LOCKFILE</span>' : '',
  ].filter(Boolean).join(' ');
  paneHdr.innerHTML = `
    <span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${esc(f.path)} ${hdrBadges}</span>
    <span class="diff-file-stats">
      ${f.adds ? `<span class="stat-add">+${f.adds}</span>` : ''}
      ${f.dels ? `<span class="stat-del">-${f.dels}</span>` : ''}
    </span>
  `;
  pane.appendChild(paneHdr);

  const paneBody = document.createElement('div');
  paneBody.className = 'diff-pane-body';

  if (f.isUntracked) {
    paneBody.innerHTML = `<pre class="code-view" style="max-height:none;border:none;border-radius:0;">${esc(f.rawText)}</pre>`;
  } else {
    const table = document.createElement('table');
    table.className = 'diff-table';
    const lang = detectLang(f.path);

    // Pure new files render full-width even in split mode (no wasted blank left pane).
    const useSplit = state.diffMode === 'split' && !f.isNew;

    if (useSplit) {
      let html = '<colgroup><col class="col-ln"><col class="col-code"><col class="col-ln"><col class="col-code"></colgroup>';
      for (const h of f.hunks) {
        html += `<tr class="hunk-row"><td colspan="4">${esc(h.header)}</td></tr>`;
        for (const r of buildSplitRows(h)) {
          html += `<tr>
            <td class="ln">${r.oldLn}</td>
            <td class="${r.oldCls}">${highlightLine(r.oldText, lang)}</td>
            <td class="ln split-mid">${r.newLn}</td>
            <td class="${r.newCls}">${highlightLine(r.newText, lang)}</td>
          </tr>`;
        }
      }
      table.innerHTML = html;
    } else if (f.isNew) {
      let html = '<colgroup><col class="col-ln"><col class="col-code"></colgroup>';
      for (const h of f.hunks) {
        html += `<tr class="hunk-row"><td colspan="2">${esc(h.header)}</td></tr>`;
        let newLn = h.newStart;
        for (const l of h.lines) {
          if (l.type === 'add') {
            html += `<tr><td class="ln">${newLn++}</td><td class="code-add">${highlightLine(l.text, lang)}</td></tr>`;
          }
        }
      }
      table.innerHTML = html;
    } else {
      let html = '<colgroup><col class="col-ln"><col class="col-ln"><col class="col-code"></colgroup>';
      for (const h of f.hunks) {
        html += `<tr class="hunk-row"><td colspan="3">${esc(h.header)}</td></tr>`;
        let oldLn = h.oldStart;
        let newLn = h.newStart;
        for (const l of h.lines) {
          if (l.type === 'add') {
            html += `<tr><td class="ln"></td><td class="ln">${newLn++}</td><td class="code-add">+${highlightLine(l.text, lang)}</td></tr>`;
          } else if (l.type === 'del') {
            html += `<tr><td class="ln">${oldLn++}</td><td class="ln"></td><td class="code-del">-${highlightLine(l.text, lang)}</td></tr>`;
          } else if (l.type === 'ctx') {
            html += `<tr><td class="ln">${oldLn++}</td><td class="ln">${newLn++}</td><td> ${highlightLine(l.text, lang)}</td></tr>`;
          }
        }
      }
      table.innerHTML = html;
    }
    paneBody.appendChild(table);
  }

  pane.appendChild(paneBody);
  container.appendChild(sidebar);
  container.appendChild(pane);
}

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
    const items = byStatus[col.id];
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
      card.className = `card status-${t.status}`;
      card.draggable = true;
      card.dataset.taskId = t.id;
      const isPerm = isPermissionBlocked(t);
      const blockedHtml = t.status === 'blocked' && t.blocked_reason
        ? `<div class="card-blocked-note${isPerm ? ' is-perm' : ''}">${isPerm ? '<strong>Permission needed:</strong> ' : ''}${esc(stripAnsi(t.blocked_reason))}</div>`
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
          <span class="project-badge">${esc(t.project_slug)}</span>
          <span class="prio-badge prio-${t.priority}">P${t.priority}</span>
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

function syncTaskModalStatusUI(t, { resetReply = false } = {}) {
  state.currentTaskStatus = t.status;
  document.getElementById('td-status-badge').textContent = t.status;
  document.getElementById('td-status').value = t.status;

  document.getElementById('btn-approve-done').classList.toggle('hidden', t.status !== 'review' && t.status !== 'blocked' && t.status !== 'waiting');
  document.getElementById('btn-move-waiting').classList.toggle('hidden', t.status !== 'blocked' && t.status !== 'triage');
  document.getElementById('btn-ignore-task').classList.toggle('hidden', t.status === 'ignored' || t.status === 'done');
  document.getElementById('btn-stop-worker').classList.toggle('hidden', t.status !== 'running');

  const banner = document.getElementById('td-blocked-banner');
  const bannerTitle = document.getElementById('td-blocked-title');
  const permBox = document.getElementById('td-perm-box');
  const permInput = document.getElementById('td-perm-input');
  if (t.status === 'blocked') {
    banner.classList.remove('hidden');
    const hasPerm = isPermissionBlocked(t);
    banner.classList.toggle('is-perm', hasPerm);
    bannerTitle.textContent = hasPerm
      ? 'Permission Requested — Approval Needed'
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
    document.getElementById('td-blocked-reason').innerHTML = renderMarkdown(stripAnsi(t.blocked_reason || 'Waiting for user input.'));
    if (resetReply) {
      document.getElementById('td-reply-input').value = '';
    }
  } else {
    banner.classList.add('hidden');
    banner.classList.remove('is-perm');
    permBox.classList.add('hidden');
  }

  document.getElementById('td-meta-bar').innerHTML = `
    <span>Attempts: ${t.attempts}/${t.max_attempts}</span>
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

async function loadLog(taskId) {
  const view = document.getElementById('td-log-view');
  view.textContent = 'Loading log...';
  try {
    const log = await api().GetTaskLog(taskId);
    view.textContent = stripAnsi(log) || 'No worker log recorded for this task yet.';
  } catch (err) {
    view.textContent = `Log error: ${err}`;
  }
}

// --- Embedded Terminal (xterm.js + Go PTY) ---
const termState = {
  term: null,
  fit: null,
  resizeObserver: null,
  resizeTimer: null,
  activeTaskId: null,
  role: 'agent', // 'agent' | 'shell'
  label: '',
  running: false,
  activeRoles: new Set(),
};

function decodeBase64Bytes(b64) {
  if (!b64) return new Uint8Array(0);
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function updateTermRoleButtons(role = termState.role) {
  const agentBtn = document.getElementById('btn-term-launch-agent');
  const shellBtn = document.getElementById('btn-term-restart');
  const agentGroup = document.getElementById('term-group-agent');
  const shellGroup = document.getElementById('term-group-shell');
  const agentClose = document.getElementById('btn-term-close-agent');
  const shellClose = document.getElementById('btn-term-close-shell');
  const agentActive = termState.activeRoles.has('agent');
  const shellActive = termState.activeRoles.has('shell');
  if (agentBtn) {
    agentBtn.classList.toggle('btn-primary', role === 'agent');
    agentBtn.classList.toggle('btn-secondary', role !== 'agent');
  }
  if (agentClose) {
    agentClose.classList.toggle('btn-primary', role === 'agent');
    agentClose.classList.toggle('btn-secondary', role !== 'agent');
  }
  if (shellBtn) {
    shellBtn.classList.toggle('btn-primary', role === 'shell');
    shellBtn.classList.toggle('btn-secondary', role !== 'shell');
  }
  if (shellClose) {
    shellClose.classList.toggle('btn-primary', role === 'shell');
    shellClose.classList.toggle('btn-secondary', role !== 'shell');
  }
  if (agentGroup) agentGroup.classList.toggle('is-active', agentActive);
  if (shellGroup) shellGroup.classList.toggle('is-active', shellActive);
  if (agentClose) agentClose.classList.toggle('hidden', !agentActive);
  if (shellClose) shellClose.classList.toggle('hidden', !shellActive);
}

async function syncTermActiveRoles(taskId) {
  if (!api() || !taskId) {
    termState.activeRoles = new Set();
    updateTermRoleButtons();
    return;
  }
  try {
    const roles = await api().GetTaskTerminalRoles(taskId);
    if (state.currentTaskId !== taskId) return;
    termState.activeRoles = new Set(roles || []);
    updateTermRoleButtons();
  } catch {
    // Ignore transient errors while refreshing role state
  }
}

function setTermStatus(label, running, sessionLabel = '') {
  const badge = document.getElementById('td-term-status');
  if (badge) {
    badge.textContent = sessionLabel ? `${sessionLabel} · ${label}` : label;
    badge.className = `status-badge ${running ? 'status-running' : 'status-todo'}`;
  }
  termState.running = !!running;
  if (sessionLabel) termState.label = sessionLabel;
}

function ensureTerminalInstance() {
  if (termState.term) return true;
  if (typeof window.Terminal !== 'function') {
    toast('xterm.js failed to load', 'error');
    return false;
  }
  const container = document.getElementById('td-term-container');
  const term = new window.Terminal({
    cursorBlink: true,
    fontSize: 13,
    fontFamily: "'FiraMono Nerd Font Mono', 'JetBrainsMono Nerd Font Mono', 'MesloLGS NF', 'Hack Nerd Font Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Symbols Nerd Font Mono', monospace",
    scrollback: 5000,
    theme: {
      background: '#0d1117',
      foreground: '#e6edf3',
      cursor: '#58a6ff',
      selectionBackground: 'rgba(88, 166, 255, 0.3)',
    },
  });
  let fit = null;
  if (window.FitAddon && typeof window.FitAddon.FitAddon === 'function') {
    fit = new window.FitAddon.FitAddon();
    term.loadAddon(fit);
  }
  term.open(container);

  // Copy/paste keybindings (Ctrl+Shift+C / Ctrl+Shift+V, Cmd+C / Cmd+V,
  // and Ctrl+C when text is selected so bare Ctrl+C still sends SIGINT).
  term.attachCustomKeyEventHandler((ev) => {
    if (ev.type !== 'keydown') return true;
    const key = ev.key.toLowerCase();
    const isCopy =
      ((ev.ctrlKey || ev.metaKey) && ev.shiftKey && key === 'c') ||
      (ev.metaKey && !ev.ctrlKey && !ev.shiftKey && key === 'c') ||
      (ev.ctrlKey && !ev.shiftKey && !ev.altKey && !ev.metaKey && key === 'c' && term.hasSelection());
    if (isCopy) {
      const sel = term.getSelection();
      if (sel) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(sel).catch(() => {});
        } else {
          const ta = document.createElement('textarea');
          ta.value = sel;
          ta.style.position = 'fixed';
          ta.style.opacity = '0';
          document.body.appendChild(ta);
          ta.select();
          try { document.execCommand('copy'); } catch {}
          ta.remove();
        }
      }
      return false;
    }
    const isPaste =
      ((ev.ctrlKey || ev.metaKey) && ev.shiftKey && key === 'v') ||
      (ev.metaKey && !ev.ctrlKey && !ev.shiftKey && key === 'v');
    if (isPaste && navigator.clipboard && navigator.clipboard.readText) {
      navigator.clipboard.readText().then((txt) => {
        if (txt && termState.running && state.currentTaskId) {
          api()?.WriteTaskTerminal(state.currentTaskId, termState.role, txt).catch(() => {});
        }
      }).catch(() => {});
      return false;
    }
    return true;
  });

  // Allow right-click copy when there is a selection.
  container.addEventListener('contextmenu', (ev) => {
    const sel = term.getSelection();
    if (!sel) return;
    ev.preventDefault();
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(sel).then(() => toast('Copied selection', 'info')).catch(() => {});
    }
  });

  term.onData((data) => {
    if (!termState.running || !state.currentTaskId) return;
    api()?.WriteTaskTerminal(state.currentTaskId, termState.role, data).catch(() => {});
  });

  const scheduleResize = () => {
    clearTimeout(termState.resizeTimer);
    termState.resizeTimer = setTimeout(() => {
      if (!document.getElementById('tab-terminal')?.classList.contains('active')) return;
      if (termState.fit) {
        try { termState.fit.fit(); } catch {}
      }
      if (termState.running && state.currentTaskId && termState.term) {
        api()?.ResizeTaskTerminal(state.currentTaskId, termState.role, termState.term.cols, termState.term.rows).catch(() => {});
      }
    }, 60);
  };

  if (typeof ResizeObserver === 'function') {
    termState.resizeObserver = new ResizeObserver(scheduleResize);
    termState.resizeObserver.observe(container);
  }
  window.addEventListener('resize', scheduleResize);

  termState.term = term;
  termState.fit = fit;
  return true;
}

function showTermEmptyState(show) {
  const emptyEl = document.getElementById('td-term-empty');
  if (emptyEl) emptyEl.classList.toggle('hidden', !show);
  if (show) {
    const cwdEl = document.getElementById('td-term-cwd');
    if (cwdEl) cwdEl.textContent = '';
    termState.label = '';
    setTermStatus('Idle', false, '');
  }
}

async function openTerminalTab(taskId) {
  if (!api() || !taskId) {
    showTermEmptyState(true);
    return;
  }
  termState.activeTaskId = taskId;
  try {
    const roles = await api().GetTaskTerminalRoles(taskId);
    if (state.currentTaskId !== taskId) return;
    termState.activeRoles = new Set(roles || []);
    if (termState.activeRoles.has('agent')) {
      updateTermRoleButtons('agent');
      openEmbeddedTerminal(taskId, 'agent');
    } else if (termState.activeRoles.has('shell')) {
      updateTermRoleButtons('shell');
      openEmbeddedTerminal(taskId, 'shell');
    } else {
      updateTermRoleButtons(termState.role);
      showTermEmptyState(true);
    }
  } catch {
    updateTermRoleButtons(termState.role);
    showTermEmptyState(true);
  }
}

async function openEmbeddedTerminal(taskId, role = 'agent') {
  showTermEmptyState(false);
  if (!api() || !ensureTerminalInstance()) return;
  const targetRole = role === 'shell' ? 'shell' : 'agent';
  termState.activeTaskId = taskId;
  termState.role = targetRole;
  updateTermRoleButtons(targetRole);
  const cwdEl = document.getElementById('td-term-cwd');

  // Preload bundled Nerd Font symbols so eza icons render immediately.
  if (document.fonts && typeof document.fonts.load === 'function') {
    document.fonts.load('13px "Symbols Nerd Font Mono"').catch(() => {});
  }

  // Allow layout flex pass before measuring columns/rows.
  await new Promise(r => requestAnimationFrame(r));
  if (termState.fit) {
    try { termState.fit.fit(); } catch {}
  }
  const cols = termState.term.cols || 80;
  const rows = termState.term.rows || 24;

  setTermStatus(targetRole === 'agent' ? 'Connecting to agent...' : 'Connecting to shell...', false, '');
  try {
    const snap = targetRole === 'agent'
      ? await api().LaunchAgentTerminal(taskId, cols, rows)
      : await api().StartTaskTerminal(taskId, cols, rows);

    if (termState.activeTaskId !== taskId || termState.role !== targetRole) return;
    if (cwdEl) cwdEl.textContent = snap.cwd || '';
    termState.term.reset();
    if (snap.buffer_b64) {
      termState.term.write(decodeBase64Bytes(snap.buffer_b64));
    }
    const label = snap.label || (snap.is_agent ? 'Agent' : 'Shell');
    if (snap.running) {
      termState.activeRoles.add(targetRole);
      setTermStatus('Running', true, label);
    } else {
      termState.activeRoles.delete(targetRole);
      setTermStatus(`Exited (${snap.exit_code})`, false, label);
    }
    updateTermRoleButtons(targetRole);
    syncTermActiveRoles(taskId);
    termState.term.focus();
  } catch (err) {
    setTermStatus('Error', false, '');
    termState.term.writeln(`\r\n[kabanx] Failed to open ${targetRole}: ${err}`);
    toast(`Terminal error: ${err}`, 'error');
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
  renderToolPresets('rp-tool-presets', 'rp-tools');
  document.getElementById('rp-active').checked = existing ? !!existing.active : true;
  document.getElementById('btn-delete-repo').classList.toggle('hidden', !existing);
  document.getElementById('repo-modal').classList.remove('hidden');
}

function openCreateTaskModal() {
  if (state.projects.length === 0) {
    toast('Add a repository first before creating tasks.', 'error');
    openRepoModal();
    return;
  }
  const sel = document.getElementById('ct-project');
  sel.innerHTML = state.projects.map(p => `<option value="${esc(p.slug)}">${esc(p.name)} (${esc(p.slug)})</option>`).join('');
  if (state.filterProject) sel.value = state.filterProject;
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
    document.getElementById('set-discover-provider').innerHTML = '<option value="">Same as Default Worker</option>' +
      settingsState.providers.map(p => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join('');
    document.getElementById('set-discover-provider').value = aiCfg.discover_provider || '';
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
    switchSettingsTab(settingsState.activeTab || 'general');
    document.getElementById('settings-modal').classList.remove('hidden');
  } catch (err) {
    toast(`Diagnostics error: ${err}`, 'error');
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

  // Escape closes topmost modal
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      document.querySelectorAll('.modal-overlay:not(.hidden)').forEach(m => m.classList.add('hidden'));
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
  document.getElementById('btn-filter-hide-done').onclick = (e) => {
    state.hideDone = !state.hideDone;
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
  wireEnterToSend(document.getElementById('td-msg-input'), sendThreadMessage);

  // Diff & Merge
  document.getElementById('btn-diff-mode').onclick = () => {
    state.diffMode = state.diffMode === 'split' ? 'unified' : 'split';
    renderDiffView();
  };
  document.getElementById('btn-refresh-diff').onclick = () => state.currentTaskId && loadDiff(state.currentTaskId);
  document.getElementById('btn-refresh-log').onclick = () => state.currentTaskId && loadLog(state.currentTaskId);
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
  document.getElementById('btn-push-pr').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      const out = await api().PushAndCreatePR(state.currentTaskId, state.currentTaskTitle, '');
      toast(out, 'ok');
      await openTaskModal(state.currentTaskId);
      refresh();
    } catch (err) {
      toast(`PR failed: ${err}`, 'error');
    }
  };
  document.getElementById('btn-merge-task').onclick = async () => {
    if (!state.currentTaskId) return;
    try {
      const out = await api().MergeTask(state.currentTaskId);
      toast(`Merged & marked done! ${out}`, 'ok');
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
          active: document.getElementById('rp-active').checked,
        });
        toast('Repository updated', 'ok');
      } else {
        await api().AddProject({
          repo_path: document.getElementById('rp-path').value.trim(),
          name: document.getElementById('rp-name').value.trim(),
          base_branch: document.getElementById('rp-branch').value.trim(),
          allowed_tools: document.getElementById('rp-tools').value.trim(),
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
        discover_provider: document.getElementById('set-discover-provider').value,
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

document.addEventListener('DOMContentLoaded', () => {
  bindEvents();
  subscribeRuntimeEvents();
  refresh();
  setInterval(refreshRelativeTimes, 30000);
});
