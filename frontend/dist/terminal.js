let deps = { api: () => null, state: {}, toast: () => {} };
export function initTerminal(d) { deps = { ...deps, ...d }; }
const api = () => deps.api();
const toast = (msg, kind) => deps.toast(msg, kind);

export const termState = {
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

export function decodeBase64Bytes(b64) {
  if (!b64) return new Uint8Array(0);
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function updateTermRoleButtons(role = termState.role) {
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
    if (deps.state.currentTaskId !== taskId) return;
    termState.activeRoles = new Set(roles || []);
    updateTermRoleButtons();
  } catch {
    // Ignore transient errors while refreshing role state
  }
}

export function setTermStatus(label, running, sessionLabel = '') {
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
        if (txt && termState.running && deps.state.currentTaskId) {
          api()?.WriteTaskTerminal(deps.state.currentTaskId, termState.role, txt).catch(() => {});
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
    if (!termState.running || !deps.state.currentTaskId) return;
    api()?.WriteTaskTerminal(deps.state.currentTaskId, termState.role, data).catch(() => {});
  });

  const scheduleResize = () => {
    clearTimeout(termState.resizeTimer);
    termState.resizeTimer = setTimeout(() => {
      if (!document.getElementById('tab-terminal')?.classList.contains('active')) return;
      if (termState.fit) {
        try { termState.fit.fit(); } catch {}
      }
      if (termState.running && deps.state.currentTaskId && termState.term) {
        api()?.ResizeTaskTerminal(deps.state.currentTaskId, termState.role, termState.term.cols, termState.term.rows).catch(() => {});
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

export function showTermEmptyState(show) {
  const emptyEl = document.getElementById('td-term-empty');
  if (emptyEl) emptyEl.classList.toggle('hidden', !show);
  if (show) {
    const cwdEl = document.getElementById('td-term-cwd');
    if (cwdEl) cwdEl.textContent = '';
    termState.label = '';
    setTermStatus('Idle', false, '');
  }
}

export async function openTerminalTab(taskId) {
  if (!api() || !taskId) {
    showTermEmptyState(true);
    return;
  }
  termState.activeTaskId = taskId;
  try {
    const roles = await api().GetTaskTerminalRoles(taskId);
    if (deps.state.currentTaskId !== taskId) return;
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

export async function openEmbeddedTerminal(taskId, role = 'agent') {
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
