// Small, dependency-free formatters used at build time (no client cost).

export function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

/** Colour refs, tab ids and URLs inside pre-highlighted terminal output. */
export function tint(line: string): string {
  let out = escapeHtml(line);
  // [e1] element refs
  out = out.replace(/\[(e\d+)\]/g, '<span class="o-ref">[$1]</span>');
  // leading 8-hex tab ids (F0DBC61D, 9C2E1A44)
  out = out.replace(/^([0-9A-F]{8})(?=\s)/, '<span class="o-ref">$1</span>');
  // http(s) URLs
  out = out.replace(/(https?:\/\/[^\s"<]+)/g, '<span class="o-url">$1</span>');
  return out;
}

/** Tokenise the (simple) JSON config blocks into spans. */
export function highlightJson(src: string): string[] {
  return src.split('\n').map((line) =>
    line.replace(
      /("(?:[^"\\]|\\.)*")(\s*:)?|([{}[\],])/g,
      (m, str: string | undefined, colon: string | undefined, punct: string | undefined) => {
        if (str) {
          if (colon) return `<span class="jk">${escapeHtml(str)}</span><span class="jp">${escapeHtml(colon)}</span>`;
          return `<span class="js">${escapeHtml(str)}</span>`;
        }
        return `<span class="jp">${escapeHtml(punct ?? m)}</span>`;
      },
    ),
  );
}

/** Split a CLI invocation like "snapshot <tab> [flags]" into name + args for colouring. */
export function splitCommand(cmd: string): { name: string; args: string } {
  const i = cmd.indexOf(' ');
  if (i === -1) return { name: cmd, args: '' };
  return { name: cmd.slice(0, i), args: cmd.slice(i) };
}
