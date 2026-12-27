// Builds a small test library with ffmpeg: a label library (<Label>_(CODE)/<Release>/) and a
// month library (YYYY/YYYY-MM/<Release>/), MP3 + FLAC, NFO, zipscript label dir, multi-disc,
// zipscript leftovers and an empty leftover dir.
//   node scripts/gen-testlibrary.mjs [outDir]
import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync, existsSync } from "node:fs";
import { join } from "node:path";

const out = process.argv[2] ?? "testmusic";
let freq = 220;

function tone(file, seconds, meta, flac) {
  if (existsSync(file)) return;
  const args = ["-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", `sine=frequency=${freq}:duration=${seconds}`];
  freq = freq >= 880 ? 220 : freq + 55;
  for (const [k, v] of Object.entries(meta)) args.push("-metadata", `${k}=${v}`);
  if (flac) args.push("-ac", "2", "-sample_fmt", "s16", "-ar", "44100", "-c:a", "flac");
  else args.push("-ac", "2", "-c:a", "libmp3lame", "-b:a", "192k", "-id3v2_version", "3");
  args.push(file);
  execFileSync("ffmpeg", args);
}

function release(dir, { artist, album, year, label, labelKey = "publisher", flac = false, tracks, nfoLabel, tagLabel, discs }) {
  const discList = discs ? Array.from({ length: discs }, (_, i) => join(dir, `CD${i + 1}`)) : [dir];
  mkdirSync(dir, { recursive: true });
  discList.forEach((d, di) => {
    mkdirSync(d, { recursive: true });
    tracks.forEach((t, i) => {
      const [title, trackArtist] = Array.isArray(t) ? t : [t, artist];
      const n = String(i + 1).padStart(2, "0");
      const file = join(d, `${n}-${trackArtist}-${title}`.toLowerCase().replace(/[^a-z0-9-]+/g, "_") + (flac ? ".flac" : ".mp3"));
      const meta = { title, artist: trackArtist, album, album_artist: artist, date: String(year), track: `${i + 1}/${tracks.length}` };
      if (discs) meta.disc = `${di + 1}/${discs}`;
      if (label) meta[flac ? "LABEL" : labelKey] = label;
      tone(file, 6, meta, flac);
    });
  });
  const base = dir.split(/[\\/]/).pop();
  writeFileSync(join(dir, `00-${base.toLowerCase()}.m3u`), "#EXTM3U\n");
  writeFileSync(join(dir, `00-${base.toLowerCase()}.sfv`), "; sfv\n");
  if (nfoLabel) {
    const box = "\xb3"; // CP437 box drawing
    writeFileSync(join(dir, `00-${base.toLowerCase()}.nfo`), Buffer.from(
      `${box}  Artist.....: ${artist.padEnd(24)} Genre......: Electronic  ${box}\r\n` +
      `${box}  Label......: ${nfoLabel.padEnd(24)} Size.......: 42,1 MB     ${box}\r\n`, "latin1"));
  }
  if (tagLabel) mkdirSync(join(dir, `[ZS] - ( Label - ${tagLabel} ) - [ZS]`), { recursive: true });
  mkdirSync(join(dir, `[ZS] - ( ${tracks.length}F - 12.3MB - COMPLETE ) - [ZS]`), { recursive: true });
}

const labels = join(out, "labels");
const mp3 = join(out, "mp3");

release(join(labels, "Ninja_Tune_(ZEN)", "Bonobo-Migration-(ZEN195)-WEB-2017-GRP"), {
  artist: "Bonobo", album: "Migration", year: 2017, tracks: ["Migration", "Break Apart", "Outlier", "Grains"], tagLabel: "Ninja Tune",
});
release(join(labels, "Ninja_Tune_(ZEN)", "Some_Artist-Double_Album-(ZEN200)-2CD-2019-GRP"), {
  artist: "Some Artist", album: "Double Album", year: 2019, discs: 2, tracks: ["Opening", "Middle", "Closing"],
});
release(join(labels, "Superordinate_Dub_Waves_(SUPDUB)", "Franky_Carbon-e_and_NaeTek-Title-(SUPDUB893)-WEB-2024-GRP"), {
  artist: "Franky Carbon-e & NaeTek", album: "Title", year: 2024, flac: true, tracks: ["Dub One", "Dub Two", "Dub Three"],
});
release(join(labels, "Kompakt_(KOM)", "Björk-Homogénic-(TPLP71)-CD-1997-GRP"), {
  artist: "Björk", album: "Homogénic", year: 1997, tracks: ["Hunter", "Jóga", "Unravel"],
});

release(join(mp3, "2024", "2024-09", "Artist_One-First_Album-(CAT001)-WEB-2024-AAA"), {
  artist: "Artist One", album: "First Album", year: 2024, tracks: ["Intro", "Song Two", "Song Three"], nfoLabel: "Kompakt Records",
});
release(join(mp3, "2024", "2024-10", "VA-DJ-Kicks__Djrum-WEB-2024-GRP"), {
  artist: "Various Artists", album: "DJ-Kicks: Djrum", year: 2024, label: "!K7 Records",
  tracks: [["Opening", "Djrum"], ["Second Piece", "Burial"], ["Third Piece", "Kode9"], ["Closing", "Djrum"]],
});
release(join(mp3, "2024", "2024-10", "Hi_Res-Lossless_Test-(HR001)-WEB-2024-FLAC"), {
  artist: "Hi Res", album: "Lossless Test", year: 2024, flac: true, label: "Audiophile Rec", tracks: ["Alpha", "Beta"],
});
// zipscript leftovers and an empty leftover dir: must not show up
mkdirSync(join(mp3, "2024", "2024-10", "(incomplete)-Foo-Bar-WEB-2024-X"), { recursive: true });
mkdirSync(join(mp3, "2024", "2024-10", "Moved_Release-Gone-WEB-2024-X"), { recursive: true });
writeFileSync(join(mp3, "2024", "2024-10", "Moved_Release-Gone-WEB-2024-X", ".placeholder"), "");
console.log(`test library written to ${out}`);
