// Generates the three fake desktop screenshots used by GET /api/devices/{id}/screen.jpg.
//
//   node web/mock/make-frames.mjs      (from the repo root; needs the `sharp` devDependency)
//
// Writes web/mock/frames/frame-1.jpg .. frame-3.jpg (1280x800). The JPEGs are committed,
// so you only need to re-run this after changing the drawings below.

import { mkdir, writeFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import sharp from 'sharp';

const W = 1280;
const H = 800;
const outDir = fileURLToPath(new URL('./frames/', import.meta.url));

const svg = (body) =>
  `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}">${body}</svg>`;

/** Rows of grey bars that read as lines of text. */
function textLines(x, y, w, rows, { gap = 22, h = 9, fill = '#c9d0d6', seed = 1 } = {}) {
  let out = '';
  for (let i = 0; i < rows; i++) {
    const k = ((i * 37 + seed * 53) % 100) / 100;
    const len = i === rows - 1 ? w * (0.35 + k * 0.3) : w * (0.82 + k * 0.18);
    out += `<rect x="${x}" y="${y + i * gap}" width="${len.toFixed(0)}" height="${h}" rx="4" fill="${fill}"/>`;
  }
  return out;
}

function windowFrame(x, y, w, h, { title = '#e9edf0', body = '#ffffff', bar = 40 } = {}) {
  return `
    <rect x="${x + 6}" y="${y + 10}" width="${w}" height="${h}" rx="12" fill="#000" opacity="0.18"/>
    <rect x="${x}" y="${y}" width="${w}" height="${h}" rx="12" fill="${body}"/>
    <path d="M${x} ${y + bar} V${y + 12} a12 12 0 0 1 12 -12 H${x + w - 12} a12 12 0 0 1 12 12 V${y + bar} Z" fill="${title}"/>
    <circle cx="${x + 22}" cy="${y + bar / 2}" r="6" fill="#ef6b5f"/>
    <circle cx="${x + 42}" cy="${y + bar / 2}" r="6" fill="#f2bf4e"/>
    <circle cx="${x + 62}" cy="${y + bar / 2}" r="6" fill="#5fc454"/>`;
}

function taskbar(active) {
  const colors = ['#3b82f6', '#f59e0b', '#10b981', '#ec4899', '#8b5cf6'];
  const icons = colors
    .map((c, i) => `<rect x="${520 + i * 56}" y="${H - 46}" width="36" height="36" rx="9" fill="${c}" opacity="${i === active ? 1 : 0.6}"/>`)
    .join('');
  return `<rect y="${H - 56}" width="${W}" height="56" fill="#0f172a" opacity="0.82"/>${icons}
    <rect x="${520 + active * 56 + 8}" y="${H - 8}" width="20" height="3" rx="1.5" fill="#fff"/>
    <rect x="${W - 150}" y="${H - 34}" width="110" height="12" rx="6" fill="#94a3b8" opacity="0.7"/>`;
}

/** Frame 1: a browser window with an article layout on a teal wallpaper. */
function browser() {
  const cards = [0, 1, 2]
    .map((i) => {
      const x = 330 + i * 270;
      const hues = ['#99d5c9', '#f5cf8a', '#a9c4f2'];
      return `<rect x="${x}" y="470" width="244" height="150" rx="10" fill="${hues[i]}"/>
        <circle cx="${x + 190}" cy="520" r="26" fill="#fff" opacity="0.55"/>
        <path d="M${x} 620 L${x + 90} 540 L${x + 150} 590 L${x + 190} 560 L${x + 244} 620 Z" fill="#fff" opacity="0.5"/>
        ${textLines(x, 640, 244, 3, { seed: i + 2, gap: 18, h: 8 })}`;
    })
    .join('');
  return svg(`
    <defs><linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#0f766e"/><stop offset="1" stop-color="#1e3a5f"/></linearGradient></defs>
    <rect width="${W}" height="${H}" fill="url(#bg)"/>
    <circle cx="1080" cy="140" r="220" fill="#fff" opacity="0.05"/>
    ${windowFrame(150, 60, 980, 640)}
    <rect x="230" y="76" width="150" height="26" rx="8" fill="#ffffff"/>
    <rect x="392" y="76" width="130" height="26" rx="8" fill="#d8dee3"/>
    <rect x="180" y="116" width="920" height="30" rx="15" fill="#eef1f4"/>
    <circle cx="202" cy="131" r="6" fill="#9aa5ae"/>
    <rect x="224" y="125" width="260" height="12" rx="6" fill="#c4ccd3"/>
    <rect x="150" y="160" width="980" height="540" fill="#f8fafb"/>
    <rect x="150" y="160" width="980" height="64" fill="#ffffff"/>
    <rect x="180" y="182" width="120" height="20" rx="6" fill="#0f766e"/>
    <rect x="860" y="184" width="60" height="14" rx="7" fill="#c9d0d6"/>
    <rect x="940" y="184" width="60" height="14" rx="7" fill="#c9d0d6"/>
    <rect x="1020" y="184" width="70" height="14" rx="7" fill="#c9d0d6"/>
    <rect x="180" y="250" width="280" height="22" rx="7" fill="#27323a"/>
    ${textLines(180, 296, 560, 5, { seed: 3 })}
    <rect x="780" y="250" width="320" height="190" rx="12" fill="#cfe7e2"/>
    <circle cx="880" cy="310" r="30" fill="#fff" opacity="0.6"/>
    <path d="M780 440 L880 350 L960 410 L1020 370 L1100 440 Z" fill="#fff" opacity="0.5"/>
    <rect x="180" y="440" width="120" height="14" rx="7" fill="#27323a" opacity="0.8"/>
    ${cards}
    ${taskbar(0)}`);
}

/** Frame 2: a word-processor style document with a side panel. */
function document_() {
  return svg(`
    <defs><linearGradient id="bg" x1="0" y1="1" x2="1" y2="0"><stop offset="0" stop-color="#312e81"/><stop offset="1" stop-color="#9d4a6b"/></linearGradient></defs>
    <rect width="${W}" height="${H}" fill="url(#bg)"/>
    ${windowFrame(90, 40, 1100, 690, { title: '#3b5bdb' })}
    <rect x="90" y="80" width="1100" height="52" fill="#f1f3f5"/>
    ${[0, 1, 2, 3, 4, 5, 6].map((i) => `<rect x="${120 + i * 60}" y="96" width="40" height="20" rx="5" fill="#cfd5da"/>`).join('')}
    <rect x="560" y="96" width="90" height="20" rx="5" fill="#b9c2ff"/>
    <rect x="90" y="132" width="1100" height="598" fill="#dfe3e8"/>
    <rect x="300" y="152" width="680" height="560" rx="4" fill="#ffffff"/>
    <rect x="360" y="196" width="360" height="26" rx="8" fill="#2b3a67"/>
    ${textLines(360, 250, 560, 6, { seed: 4 })}
    <rect x="360" y="400" width="200" height="16" rx="6" fill="#2b3a67" opacity="0.8"/>
    ${textLines(360, 436, 560, 5, { seed: 7 })}
    <rect x="360" y="560" width="250" height="120" rx="8" fill="#dbe4ff"/>
    <path d="M360 680 L430 610 L490 650 L540 620 L610 680 Z" fill="#91a7ff"/>
    ${textLines(640, 570, 280, 4, { seed: 9 })}
    <rect x="1000" y="152" width="170" height="560" fill="#eceff3"/>
    ${textLines(1016, 176, 138, 8, { seed: 5, gap: 30, h: 10 })}
    <rect x="360" y="396" width="2" height="22" fill="#3b5bdb"/>
    ${taskbar(1)}`);
}

/** Frame 3: a blocky sandbox-game style scene (no text, no brand). */
function game() {
  let blocks = '';
  const greens = ['#5fa043', '#4f8f38', '#6bb04b'];
  const dirt = ['#8a5a36', '#7a4d2d'];
  for (let col = 0; col < 16; col++) {
    const top = 520 - ((col * 7) % 5) * 40 - (col > 5 && col < 10 ? 80 : 0);
    blocks += `<rect x="${col * 80}" y="${top}" width="80" height="40" fill="${greens[col % 3]}" stroke="#3f7a2c" stroke-width="2"/>`;
    for (let y = top + 40; y < H; y += 40) {
      blocks += `<rect x="${col * 80}" y="${y}" width="80" height="40" fill="${dirt[(col + y / 40) % 2]}" stroke="#5e3a20" stroke-width="2" opacity="0.95"/>`;
    }
  }
  const hotbar = Array.from({ length: 9 }, (_, i) => {
    const c = ['#c0c8d0', '#d4a24e', '#7aa9d6', '#b0583a', '#8bc34a', '#e0e0e0', '#9575cd', '#ffb74d', '#4db6ac'][i];
    return `<rect x="${i * 56 + 4}" y="4" width="48" height="48" fill="#2d2d2d" opacity="0.75" stroke="${i === 3 ? '#fff' : '#777'}" stroke-width="${i === 3 ? 4 : 2}"/>
      <rect x="${i * 56 + 16}" y="16" width="24" height="24" fill="${c}"/>`;
  }).join('');
  const hearts = Array.from({ length: 10 }, (_, i) => `<rect x="${i * 26}" y="0" width="20" height="18" fill="#d93232" opacity="${i < 8 ? 1 : 0.3}"/>`).join('');
  return svg(`
    <defs><linearGradient id="sky" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#5aa9e6"/><stop offset="1" stop-color="#cfe9ff"/></linearGradient></defs>
    <rect width="${W}" height="${H}" fill="url(#sky)"/>
    <rect x="980" y="70" width="90" height="90" fill="#ffe27a"/>
    <rect x="160" y="110" width="200" height="44" rx="4" fill="#fff" opacity="0.9"/>
    <rect x="220" y="80" width="120" height="44" rx="4" fill="#fff" opacity="0.9"/>
    <rect x="640" y="190" width="240" height="44" rx="4" fill="#fff" opacity="0.85"/>
    ${blocks}
    <rect x="610" y="392" width="60" height="128" fill="#3b6fb6"/>
    <rect x="610" y="344" width="60" height="48" fill="#e0b48a"/>
    <rect x="620" y="360" width="12" height="12" fill="#2f2f2f"/>
    <rect x="648" y="360" width="12" height="12" fill="#2f2f2f"/>
    <g transform="translate(404 700)">${hearts}</g>
    <g transform="translate(388 738)">${hotbar}</g>
    <rect x="628" y="396" width="24" height="3" fill="#fff" opacity="0.8"/>
    <rect x="639" y="385" width="3" height="24" fill="#fff" opacity="0.8"/>`);
}

await mkdir(outDir, { recursive: true });
const frames = [browser(), document_(), game()];
for (const [i, markup] of frames.entries()) {
  const jpg = await sharp(Buffer.from(markup)).jpeg({ quality: 72, mozjpeg: true }).toBuffer();
  await writeFile(`${outDir}frame-${i + 1}.jpg`, jpg);
  console.log(`frame-${i + 1}.jpg ${jpg.length} bytes`);
}
