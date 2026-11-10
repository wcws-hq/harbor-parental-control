// Generates the PWA icons in public/icons from one geometric mark.
// Run with: node scripts/icons.mjs (needs the sharp dev dependency).
import { mkdir, writeFile } from "node:fs/promises";
import sharp from "sharp";

const BG = "#14b8a6";
const INK = "#03201c";
const out = new URL("../public/icons/", import.meta.url);

function mark(scale) {
  return `<g transform="translate(256 256) scale(${scale}) translate(-256 -256)">
    <path d="M150 384 V262 a106 106 0 0 1 212 0 V384" fill="none" stroke="${INK}" stroke-width="44"
      stroke-linecap="round" stroke-linejoin="round"/>
    <circle cx="256" cy="314" r="34" fill="${INK}"/>
  </g>`;
}

function svg({ rounded, scale }) {
  const radius = rounded ? 112 : 0;
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" width="512" height="512">
    <rect width="512" height="512" rx="${radius}" fill="${BG}"/>${mark(scale)}</svg>`;
}

await mkdir(out, { recursive: true });
await writeFile(new URL("mark.svg", out), svg({ rounded: true, scale: 1 }));

const targets = [
  ["icon-192.png", 192, { rounded: true, scale: 1 }],
  ["icon-512.png", 512, { rounded: true, scale: 1 }],
  ["maskable-512.png", 512, { rounded: false, scale: 0.78 }],
  ["apple-touch-icon.png", 180, { rounded: false, scale: 0.9 }],
];
for (const [name, size, opts] of targets) {
  await sharp(Buffer.from(svg(opts))).resize(size, size).png({ compressionLevel: 9 }).toFile(new URL(name, out).pathname);
}
