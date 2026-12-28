import { esc } from './markdown.js';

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

export function renderDiffView(state) {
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
      renderDiffView(state);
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
