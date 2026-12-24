// Generates the static OpenGraph image (1200×630) and the Apple touch icon in the
// house style: a terminal on the dark canvas, hairlines, one accent. No gradients.
//
//   npm run og
//
import { createCanvas, GlobalFonts } from '@napi-rs/canvas';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { writeFileSync } from 'node:fs';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const pub = join(root, 'public');

GlobalFonts.registerFromPath(join(pub, 'fonts', 'JetBrainsMono-latin-var.woff2'), 'JBM');

const C = {
  bg: '#0B0C0A',
  raised: '#121410',
  inset: '#171A14',
  fg: '#E8E6DE',
  muted: '#9A9B90',
  faint: '#5E6057',
  line: '#262922',
  lineStrong: '#3A3E33',
  accent: '#9EE04A',
  accentDim: '#5E8A2E',
};

/* ------------------------------------------------------------------ OG image */
function og() {
  const W = 1200;
  const H = 630;
  const c = createCanvas(W, H);
  const g = c.getContext('2d');
  g.textBaseline = 'alphabetic';

  // canvas
  g.fillStyle = C.bg;
  g.fillRect(0, 0, W, H);

  // 12-column hairline grid (24px gutters, 64px outer margin)
  const left = 64;
  const right = W - 64;
  const cols = 12;
  const gap = 24;
  const colW = (right - left - gap * (cols - 1)) / cols;
  g.strokeStyle = C.line;
  g.globalAlpha = 0.6;
  g.lineWidth = 1;
  for (let i = 0; i < cols; i++) {
    const x = Math.round(left + i * (colW + gap)) + 0.5;
    g.beginPath();
    g.moveTo(x, 0);
    g.lineTo(x, H);
    g.stroke();
  }
  g.globalAlpha = 1;

  // top bar
  g.fillStyle = C.bg;
  g.fillRect(0, 0, W, 88);
  g.fillStyle = C.accent;
  g.font = '700 30px "JBM"';
  g.fillText('>', left, 56);
  g.fillStyle = C.fg;
  g.fillText('bxw', left + 24, 56);
  g.font = '400 15px "JBM"';
  const pill = 'v0.1.0';
  const pw = g.measureText(pill).width + 14;
  g.strokeStyle = C.line;
  g.strokeRect(left + 96.5, 36.5, pw, 24);
  g.fillStyle = C.muted;
  g.fillText(pill, left + 103, 53);
  g.textAlign = 'right';
  g.font = '400 16px "JBM"';
  g.fillStyle = C.muted;
  g.fillText('github.com/arnavxchaurasia/bxw', right, 54);
  g.textAlign = 'left';
  g.strokeStyle = C.line;
  g.beginPath();
  g.moveTo(0, 88.5);
  g.lineTo(W, 88.5);
  g.stroke();

  // headline (mono, restrained scale)
  g.fillStyle = C.fg;
  g.font = '600 52px "JBM"';
  g.fillText('Let your agent use the browser', left, 176);
  const l2 = 'you already have open.';
  g.fillText(l2, left, 242);
  const l2w = g.measureText(l2).width;
  g.fillStyle = C.accent;
  g.fillRect(left + l2w + 10, 242 - 42, 26, 46);

  // terminal window
  const tx = left;
  const ty = 292;
  const tw = 712;
  const th = 262;
  g.fillStyle = C.raised;
  g.fillRect(tx, ty, tw, th);
  g.strokeStyle = C.line;
  g.strokeRect(tx + 0.5, ty + 0.5, tw - 1, th - 1);
  g.fillStyle = C.accentDim;
  g.fillRect(tx, ty, tw, 1);
  // bar
  g.strokeStyle = C.line;
  g.beginPath();
  g.moveTo(tx, ty + 36.5);
  g.lineTo(tx + tw, ty + 36.5);
  g.stroke();
  g.strokeStyle = C.lineStrong;
  g.lineWidth = 1.2;
  for (let i = 0; i < 3; i++) {
    g.beginPath();
    g.arc(tx + 20 + i * 16, ty + 18.5, 4.5, 0, Math.PI * 2);
    g.stroke();
  }
  g.lineWidth = 1;
  g.font = '400 15px "JBM"';
  g.fillStyle = C.fg;
  g.fillText('bxw', tx + 74, ty + 24);
  g.fillStyle = C.muted;
  g.fillText(' / powershell · quickstart', tx + 74 + g.measureText('bxw ').width - 6, ty + 24);

  // terminal body
  const lx = tx + 20;
  const lh = 29;
  let y = ty + 72;
  const prompt = 'PS C:\\> ';
  const cmd = (text) => {
    g.font = '400 16px "JBM"';
    g.fillStyle = C.muted;
    g.fillText(prompt, lx, y);
    const pw2 = g.measureText(prompt).width;
    g.fillStyle = C.fg;
    g.fillText(text, lx + pw2, y);
    y += lh;
  };
  const out = (text, color) => {
    g.font = '400 16px "JBM"';
    g.fillStyle = color;
    g.fillText(text, lx, y);
    y += lh;
  };
  cmd('bxw launch edge https://news.ycombinator.com');
  out('daemon up · edge · tab F0DBC61D', C.accent);
  cmd('bxw snapshot F0DBC61D --budget 400');
  g.font = '400 16px "JBM"';
  g.fillStyle = C.accent;
  g.fillText('[e7]', lx, y);
  const rw = g.measureText('[e7]').width;
  g.fillStyle = C.fg;
  g.fillText(' link "Show HN: bxw – drive your real browser from an AI agent"', lx + rw, y);
  y += lh;
  cmd('bxw click F0DBC61D e7');
  out('clicked e7 -> 14 nodes changed', C.accent);

  // right column: the numbers
  const sx = 814;
  const stats = [
    ['28', 'MCP tools', C.fg],
    ['10–50×', 'fewer tokens on iterative turns', C.fg],
    ['0', 'telemetry requests', C.fg],
    ['1', 'static binary · 0 runtimes', C.fg],
  ];
  let sy = 340;
  stats.forEach(([n, cap, color]) => {
    g.font = '600 44px "JBM"';
    g.fillStyle = color;
    g.fillText(n, sx, sy);
    g.font = '400 13px "JBM"';
    g.fillStyle = C.muted;
    g.fillText(cap.toUpperCase(), sx, sy + 22);
    sy += 62;
  });

  // footnote
  g.fillStyle = C.muted;
  g.font = '400 14px "JBM"';
  g.fillText('Windows 10 · 11  ·  x64 + ARM64  ·  MIT  ·  single Go binary, zero runtimes', left, 600);

  writeFileSync(join(pub, 'og.png'), c.toBuffer('image/png'));
  console.log('wrote public/og.png (1200×630)');
}

/* ------------------------------------------------------------------ apple touch icon */
function icon() {
  const S = 180;
  const c = createCanvas(S, S);
  const g = c.getContext('2d');
  g.scale(S / 64, S / 64);
  g.fillStyle = C.bg;
  g.fillRect(0, 0, 64, 64);
  g.lineCap = 'square';
  g.lineJoin = 'miter';
  g.strokeStyle = C.accent;
  g.lineWidth = 6.5;
  g.beginPath();
  g.moveTo(13, 17);
  g.lineTo(28, 32);
  g.lineTo(13, 47);
  g.stroke();
  g.fillStyle = C.accent;
  g.fillRect(35, 42, 16, 6.5);
  writeFileSync(join(pub, 'apple-touch-icon.png'), c.toBuffer('image/png'));
  console.log('wrote public/apple-touch-icon.png (180×180)');
}

og();
icon();
