export function esc(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

// --- Safe Lightweight Markdown Renderer ---
export function renderInlineMd(text) {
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

export function renderMarkdown(src) {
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
