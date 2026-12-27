import { Disc3, Folder as FolderIcon, Play, Tag } from "lucide-react";
import { forwardRef, memo, useEffect, useImperativeHandle, useRef, useState } from "react";
import type { Folder } from "../api/types";
import { duration, number } from "../lib/format";
import { queueThumb, thumbKnown, thumbUrl } from "../lib/thumbs";
import { useAppStore } from "../stores/app";
import { EpisodeBadge, ReleaseName, playFolder, useLongPress } from "./rows";
import { VirtualList, type VirtualListHandle } from "./VirtualList";

const MIN_TILE = 150; // px
const GAP = 12;
const PAD = 16;
const CAPTION = 64; // name (up to 3 lines) and facts under the cover

function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [w, setW] = useState(0);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setW(el.clientWidth));
    ro.observe(el);
    setW(el.clientWidth);
    return () => ro.disconnect();
  }, []);
  return [ref, w] as const;
}

/** The square of a tile: the cover (a label folder: the logo of its label), or an icon when there is none. */
export function Thumb({ f }: { f: Folder }) {
  const [src, setSrc] = useState<string | null>(() => (thumbKnown(f.id, f.cover) ? thumbUrl(f.id) : null));
  useEffect(() => {
    const known = thumbKnown(f.id, f.cover);
    if (known !== null) return setSrc(known ? thumbUrl(f.id) : null);
    setSrc(null);
    return queueThumb(f.id, (ok) => setSrc(ok ? thumbUrl(f.id) : null)); // cancelled when the tile scrolls away
  }, [f.id, f.cover]);
  if (src) return <img src={src} alt="" loading="lazy" draggable={false} className="size-full object-cover" />;
  const Icon = f.isRelease ? Disc3 : f.labelId ? Tag : FolderIcon;
  return (
    <div className="flex size-full items-center justify-center bg-elev text-muted">
      <Icon size={40} strokeWidth={1.2} className={f.isRelease ? "text-accent/70" : ""} />
    </div>
  );
}

const Tile = memo(function Tile({ f, size, trimSeries, onOpen }: { f: Folder | undefined; size: number; trimSeries?: boolean; onOpen(f: Folder): void }) {
  const openSheet = useAppStore((s) => s.openSheet);
  const press = useLongPress(() => f && openSheet({ kind: "folder", folder: f }));
  if (!f) {
    return (
      <div style={{ width: size }} aria-hidden>
        <div className="animate-pulse rounded-lg bg-elev/60" style={{ height: size }} />
      </div>
    );
  }
  const tag = f.series || f.genre;
  return (
    <div
      role="gridcell"
      style={{ width: size }}
      className="group cursor-pointer select-none"
      onClick={() => !press.swallow() && onOpen(f)}
      {...press.handlers}
    >
      <div className="relative overflow-hidden rounded-lg border border-line bg-panel group-hover:border-accent/60" style={{ height: size }}>
        <Thumb f={f} />
        {f.isRelease && (
          <button
            type="button"
            aria-label="play"
            onClick={(e) => {
              e.stopPropagation();
              playFolder(f);
            }}
            className="absolute bottom-2 right-2 hidden size-9 items-center justify-center rounded-full bg-accent text-accent-fg shadow-lg hover:brightness-110 group-hover:flex"
          >
            <Play size={16} fill="currentColor" />
          </button>
        )}
      </div>
      <div className="mt-1.5 line-clamp-3 break-all font-mono text-[11px] leading-[1.3]" title={f.name}>
        {f.isRelease ? (
          <>
            <EpisodeBadge episode={f.episode} />
            <ReleaseName name={f.name} episode={f.episode} trimSeries={trimSeries} />
          </>
        ) : (
          <span className="font-semibold">{f.name}</span>
        )}
      </div>
      <div className="mt-0.5 truncate text-[10.5px] text-muted" title={tag ?? undefined}>
        {f.isRelease ? `${f.relTracks} trk · ${duration(f.durationMs)}` : `${number(f.children)} dirs`}
        {f.isRelease && tag && <span className="text-accent"> · {tag}</span>}
      </div>
    </div>
  );
});

interface Props {
  items: (Folder | undefined)[];
  total: number;
  trimSeries?: boolean;
  onOpen(f: Folder): void;
  /** the index of the last tile that is rendered (the caller loads the next page near the end) */
  onRangeEnd?(lastItem: number): void;
  onScrollTop?(scrollTop: number): void;
  className?: string;
  scrollKey?: string; // keeps the scroll position (see VirtualList)
}

/** Releases and dirs as cover tiles in rows; only the visible rows are in the DOM. */
export const FolderGrid = forwardRef<VirtualListHandle, Props>(function FolderGrid({ items, total, trimSeries, onOpen, onRangeEnd, onScrollTop, className = "", scrollKey }, ref) {
  const [box, width] = useWidth();
  const inner = width - 2 * PAD;
  const cols = Math.max(2, Math.floor((inner + GAP) / (MIN_TILE + GAP)));
  const size = Math.max(80, Math.floor((inner - (cols - 1) * GAP) / cols));
  const rows = Math.ceil(total / cols);
  const list = useRef<VirtualListHandle>(null);
  useImperativeHandle(ref, () => ({ scrollToIndex: (i, align) => list.current?.scrollToIndex(Math.floor(i / cols), align) }), [cols]);
  return (
    <div ref={box} className={`flex min-h-0 flex-1 flex-col ${className}`}>
      {width > 0 && (
        <VirtualList
          ref={list}
          className="min-h-0 flex-1 pb-4"
          count={rows}
          rowHeight={size + CAPTION + GAP}
          overscan={3}
          onRangeEnd={onRangeEnd && ((row) => onRangeEnd(Math.min(total - 1, (row + 1) * cols - 1)))}
          onScrollTop={onScrollTop}
          getKey={(r) => `g${r}:${cols}`}
          scrollKey={scrollKey && `${scrollKey}:grid${cols}`}
          renderRow={(r) => (
            <div role="row" className="flex px-4" style={{ gap: GAP }}>
              {Array.from({ length: Math.min(cols, total - r * cols) }, (_, c) => (
                <Tile key={items[r * cols + c]?.id ?? `s${c}`} f={items[r * cols + c]} size={size} trimSeries={trimSeries} onOpen={onOpen} />
              ))}
            </div>
          )}
        />
      )}
    </div>
  );
});
