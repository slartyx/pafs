// Renders the app icon (a folder outline with a play triangle on a dark tile, as in
// frontend/public/favicon.svg) as PNGs for the PWA manifest.
//   node scripts/gen-icons.mjs
import { deflateSync } from "node:zlib";
import { mkdirSync, writeFileSync } from "node:fs";

const BG = [11, 13, 16], LINE = [232, 230, 227], PLAY = [52, 211, 153];
// on a 64 grid: the folder outline (stroke 3.5, round joins) and the play triangle
const folder = [[10, 20], [25, 20], [30, 25], [54, 25], [54, 53], [10, 53]];
const play = [[28, 32], [40, 39], [28, 46]];
const half = 1.75;

function inRoundRect(px, py, x, y, w, h, r) {
  const cx = Math.min(Math.max(px, x + r), x + w - r), cy = Math.min(Math.max(py, y + r), y + h - r);
  return (px - cx) ** 2 + (py - cy) ** 2 <= r * r;
}

function nearSegment(px, py, [ax, ay], [bx, by], d) {
  const dx = bx - ax, dy = by - ay;
  const t = Math.max(0, Math.min(1, ((px - ax) * dx + (py - ay) * dy) / (dx * dx + dy * dy)));
  return (px - ax - t * dx) ** 2 + (py - ay - t * dy) ** 2 <= d * d;
}

function onOutline(px, py) {
  return folder.some((p, i) => nearSegment(px, py, p, folder[(i + 1) % folder.length], half));
}

function inTriangle(px, py) {
  const s = (a, b) => (px - b[0]) * (a[1] - b[1]) - (a[0] - b[0]) * (py - b[1]);
  const d1 = s(play[0], play[1]), d2 = s(play[1], play[2]), d3 = s(play[2], play[0]);
  return !((d1 < 0 || d2 < 0 || d3 < 0) && (d1 > 0 || d2 > 0 || d3 > 0));
}

function render(size, { maskable = false, rounded = true } = {}) {
  const raw = Buffer.alloc((size * 4 + 1) * size);
  const scale = maskable ? 0.7 : 1, off = (64 - 64 * scale) / 2;
  for (let y = 0; y < size; y++) {
    raw[y * (size * 4 + 1)] = 0;
    for (let x = 0; x < size; x++) {
      let a = 0;
      const sum = [0, 0, 0];
      // 4x4 supersampling for smooth edges
      for (let sy = 0; sy < 4; sy++) for (let sx = 0; sx < 4; sx++) {
        const gx = ((x + (sx + 0.5) / 4) / size) * 64, gy = ((y + (sy + 0.5) / 4) / size) * 64;
        const inTile = maskable || !rounded || inRoundRect(gx, gy, 0, 0, 64, 64, 14);
        if (!inTile) continue;
        a++;
        const lx = (gx - off) / scale, ly = (gy - off) / scale;
        const c = inTriangle(lx, ly) ? PLAY : onOutline(lx, ly) ? LINE : BG;
        for (let k = 0; k < 3; k++) sum[k] += c[k];
      }
      const i = y * (size * 4 + 1) + 1 + x * 4;
      for (let k = 0; k < 3; k++) raw[i + k] = a ? Math.round(sum[k] / a) : 0;
      raw[i + 3] = Math.round((a / 16) * 255);
    }
  }
  return png(size, raw);
}

function crc32(buf) {
  let c, crc = 0xffffffff;
  for (let n = 0; n < buf.length; n++) {
    c = (crc ^ buf[n]) & 0xff;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    crc = (crc >>> 8) ^ c;
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4); len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type), data]);
  const crc = Buffer.alloc(4); crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}

function png(size, raw) {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0); ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8; ihdr[9] = 6; ihdr[10] = 0; ihdr[11] = 0; ihdr[12] = 0;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw, { level: 9 })), chunk("IEND", Buffer.alloc(0))]);
}

const dir = "frontend/public/icons";
mkdirSync(dir, { recursive: true });
writeFileSync(`${dir}/icon-192.png`, render(192));
writeFileSync(`${dir}/icon-512.png`, render(512));
writeFileSync(`${dir}/maskable-512.png`, render(512, { maskable: true }));
writeFileSync(`${dir}/apple-touch-icon.png`, render(180, { rounded: false }));
console.log("icons written to", dir);
