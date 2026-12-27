import { Copy, Maximize, Minimize, Palette, X } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import { useAppStore } from "../stores/app";
import { IconButton, Spinner } from "./ui";

/** The NFO of a release in the VGA font of DOS, so its ASCII/ANSI art lines up (like J.A.N.E.). */

// CGA colors in ANSI order (black, red, green, brown, blue, magenta, cyan, gray), then bright
const CGA = ["#000", "#a00", "#0a0", "#a50", "#00a", "#a0a", "#0aa", "#aaa", "#555", "#f55", "#5f5", "#ff5", "#55f", "#f5f", "#5ff", "#fff"];

interface Seg {
  text: string;
  fg: number | null; // CGA index, null = default color
  bg: number | null;
}

/** Splits the text into colored runs (SGR sequences; cursor-forward becomes spaces, other escape
 * sequences are dropped), expands tabs, and counts the widest line. */
function parse(text: string): { segs: Seg[]; cols: number } {
  const segs: Seg[] = [];
  let fg: number | null = null;
  let bg: number | null = null;
  let bold = false;
  let col = 0;
  let cols = 0;
  const add = (s: string) => {
    let out = "";
    for (const ch of s) {
      if (ch === "\n") {
        cols = Math.max(cols, col);
        col = 0;
        out += ch;
      } else if (ch === "\t") {
        const n = 8 - (col % 8);
        out += " ".repeat(n);
        col += n;
      } else {
        out += ch;
        col++;
      }
    }
    if (!out) return;
    const f = fg === null ? (bold ? 15 : null) : bold && fg < 8 ? fg + 8 : fg;
    const last = segs[segs.length - 1];
    if (last && last.fg === f && last.bg === bg) last.text += out;
    else segs.push({ text: out, fg: f, bg });
  };
  const re = /\x1b\[([0-9;?]*)([A-Za-z])/g;
  let at = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    add(text.slice(at, m.index));
    at = re.lastIndex;
    const args = m[1].split(";").map((a) => (a === "" ? 0 : Number(a)));
    if (m[2] === "C") add(" ".repeat(args[0] || 1));
    if (m[2] !== "m") continue;
    for (const a of args) {
      if (a === 0) [fg, bg, bold] = [null, null, false];
      else if (a === 1) bold = true;
      else if (a === 22) bold = false;
      else if (a >= 30 && a <= 37) fg = a - 30;
      else if (a === 39) fg = null;
      else if (a >= 40 && a <= 47) bg = a - 40;
      else if (a === 49) bg = null;
      else if (a >= 90 && a <= 97) fg = a - 82;
      else if (a >= 100 && a <= 107) bg = a - 92;
    }
  }
  add(text.slice(at).replace(/\x1b/g, ""));
  return { segs, cols: Math.max(cols, col, 1) };
}

function stored(key: string, fallback: boolean) {
  try {
    const v = localStorage.getItem(key);
    return v === null ? fallback : v === "1";
  } catch {
    return fallback;
  }
}

function store(key: string, v: boolean) {
  try {
    localStorage.setItem(key, v ? "1" : "0");
  } catch {
    /* blocked */
  }
}

/** The ".nfo" chip of the release view; opens the viewer. */
export function NfoButton({ folderId }: { folderId: number }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="ml-2 inline-flex h-5 items-center rounded border border-line px-1.5 align-middle font-mono text-[11px] text-muted hover:border-accent hover:text-accent"
        title="show nfo"
      >
        .nfo
      </button>
      {open && <NfoViewer folderId={folderId} onClose={() => setOpen(false)} />}
    </>
  );
}

function NfoViewer({ folderId, onClose }: { folderId: number; onClose(): void }) {
  const [files, setFiles] = useState<{ name: string; text: string }[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tab, setTab] = useState(0);
  const [dos, setDos] = useState(() => stored("pafs.nfo.dos", true)); // gray on black, else theme colors
  const [fit, setFit] = useState(() => stored("pafs.nfo.fit", true)); // fit the width, else 1:1
  const [width, setWidth] = useState(0);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    api.folderNfo(folderId).then(setFiles, (e) => setError((e as Error).message));
  }, [folderId]);

  // keys stay in the viewer: Escape closes, the list below does not see arrows, space, backspace
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key !== "Escape") return; // copy etc.
      e.stopImmediatePropagation();
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);

  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setWidth(el.clientWidth));
    ro.observe(el);
    return () => ro.disconnect();
  }, [files]);

  const file = files?.[tab];
  const parsed = useMemo(() => (file ? parse(file.text) : null), [file]);
  // the VGA glyph is half as wide as the font size; fitting caps at 1.5x the native 16px
  const size = parsed && fit && width ? Math.max(4, Math.min(24, (width - 32) / (parsed.cols * 0.5))) : 16;
  const fgDefault = dos ? CGA[7] : "var(--text-primary)";
  const bgDefault = dos ? "#000" : "var(--bg-secondary)";

  const copy = () => {
    if (!file) return;
    navigator.clipboard?.writeText(file.text.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "")).then(
      () => useAppStore.getState().notify("nfo copied"),
      () => useAppStore.getState().notify("copy not allowed"),
    );
  };

  return (
    <div className="fixed inset-0 z-50 flex flex-col bg-bg pt-safe pb-safe" role="dialog" aria-label="nfo">
      <div className="flex shrink-0 items-center gap-1 border-b border-line px-2 py-1">
        <div className="flex min-w-0 flex-1 gap-1 overflow-x-auto [scrollbar-width:none]">
          {files && files.length > 1 ? (
            files.map((f, i) => (
              <button
                key={f.name}
                type="button"
                onClick={() => setTab(i)}
                className={`shrink-0 rounded-full px-3 py-1 font-mono text-xs ${i === tab ? "bg-accent text-accent-fg" : "text-muted hover:text-fg"}`}
              >
                {f.name}
              </button>
            ))
          ) : (
            <span className="truncate px-2 font-mono text-xs text-muted">{file?.name ?? "nfo"}</span>
          )}
        </div>
        <IconButton label={dos ? "theme colors" : "dos colors"} active={dos} onClick={() => (setDos(!dos), store("pafs.nfo.dos", !dos))}>
          <Palette size={17} />
        </IconButton>
        <IconButton label={fit ? "1:1" : "fit width"} onClick={() => (setFit(!fit), store("pafs.nfo.fit", !fit))}>
          {fit ? <Minimize size={17} /> : <Maximize size={17} />}
        </IconButton>
        <IconButton label="copy" onClick={copy} disabled={!file}>
          <Copy size={17} />
        </IconButton>
        <IconButton label="close (esc)" onClick={onClose}>
          <X size={20} />
        </IconButton>
      </div>
      <div ref={box} className="min-h-0 flex-1 overflow-auto" style={{ background: bgDefault }}>
        {error ? (
          <div className="p-6 text-sm text-muted">{error}</div>
        ) : !files ? (
          <div className="flex justify-center py-16">
            <Spinner />
          </div>
        ) : !parsed ? (
          <div className="p-6 text-sm text-muted">no nfo</div>
        ) : (
          <pre
            className="m-0 inline-block min-w-full p-4"
            style={{ fontFamily: "pafs-vga, monospace", fontSize: `${size}px`, lineHeight: 1, color: fgDefault, whiteSpace: "pre" }}
          >
            {parsed.segs.map((s, i) =>
              s.fg === null && s.bg === null ? (
                s.text
              ) : (
                <span key={i} style={{ color: s.fg === null ? undefined : CGA[s.fg], background: s.bg === null ? undefined : CGA[s.bg] }}>
                  {s.text}
                </span>
              ),
            )}
          </pre>
        )}
      </div>
    </div>
  );
}
