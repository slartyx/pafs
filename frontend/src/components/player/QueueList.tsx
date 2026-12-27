import { ChevronDown, ChevronUp, GripVertical, Save, Trash2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { duration } from "../../lib/format";
import { useCoarse } from "../../hooks/useMediaQuery";
import { usePlayerStore } from "../../stores/player";
import { Eq, Empty, IconButton } from "../ui";
import { VirtualList, type VirtualListHandle } from "../VirtualList";
import { SavePlaylistDialog } from "../PlaylistDialogs";

const ROW = 52;

/** The queue: click to jump, drag (mouse) or arrows (touch) to reorder, x to remove. */
export function QueueList({ className = "" }: { className?: string }) {
  const queue = usePlayerStore((s) => s.queue);
  const current = usePlayerStore((s) => s.current);
  const playing = usePlayerStore((s) => s.isPlaying);
  const coarse = useCoarse();
  const [drag, setDrag] = useState<number | null>(null);
  const [over, setOver] = useState<number | null>(null);
  const list = useRef<VirtualListHandle>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (current >= 0) list.current?.scrollToIndex(current);
  }, [current]);

  if (!queue.length) return <Empty>queue empty</Empty>;

  return (
    <div className={`flex min-h-0 flex-col ${className}`}>
      <div className="flex items-center justify-between px-4 py-2 text-xs text-muted">
        <span>
          {current + 1} / {queue.length} tracks
        </span>
        <span className="flex items-center gap-1">
          <button type="button" className="inline-flex items-center gap-1 rounded px-2 py-1 hover:bg-elev" onClick={() => setSaving(true)}>
            <Save size={13} /> save as playlist
          </button>
          <button type="button" className="inline-flex items-center gap-1 rounded px-2 py-1 hover:bg-elev" onClick={() => usePlayerStore.getState().clear()}>
            <Trash2 size={13} /> clear
          </button>
        </span>
      </div>
      {saving && <SavePlaylistDialog trackIds={() => usePlayerStore.getState().queue.map((q) => q.track.id)} onClose={() => setSaving(false)} />}
      <VirtualList
        ref={list}
        className="min-h-0 flex-1"
        count={queue.length}
        rowHeight={ROW}
        getKey={(i) => queue[i].uid}
        renderRow={(i) => {
          const it = queue[i];
          const isCur = i === current;
          return (
            <div
              draggable={!coarse}
              onDragStart={(e) => {
                setDrag(i);
                e.dataTransfer.effectAllowed = "move";
              }}
              onDragOver={(e) => {
                if (drag === null) return;
                e.preventDefault();
                setOver(i);
              }}
              onDrop={(e) => {
                e.preventDefault();
                if (drag !== null) usePlayerStore.getState().move(drag, i);
                setDrag(null);
                setOver(null);
              }}
              onDragEnd={() => {
                setDrag(null);
                setOver(null);
              }}
              onClick={() => usePlayerStore.getState().jumpTo(i)}
              className={`group mx-1 flex h-full cursor-pointer items-center gap-2 rounded-md px-2 ${
                isCur ? "bg-sel" : "hover:bg-elev"
              } ${over === i && drag !== null && drag !== i ? "ring-1 ring-accent" : ""} ${drag === i ? "opacity-40" : ""}`}
            >
              {!coarse && <GripVertical size={14} className="shrink-0 cursor-grab text-muted opacity-0 group-hover:opacity-100" />}
              <span className="w-5 shrink-0 text-center">{isCur ? <Eq playing={playing} /> : null}</span>
              <div className="min-w-0 flex-1">
                <div className={`truncate text-sm ${isCur ? "text-accent" : ""}`}>{it.track.title}</div>
                <div className="truncate text-xs text-muted">
                  {it.track.artist ?? it.track.release}
                  {it.track.genre && <span className="opacity-80"> · {it.track.genre}</span>}
                </div>
              </div>
              <span className="font-mono text-[11px] tabular-nums text-muted">{duration(it.track.durationMs)}</span>
              {coarse && (
                <>
                  <IconButton label="move up" className="size-8" disabled={i === 0} onClick={(e) => { e.stopPropagation(); usePlayerStore.getState().move(i, i - 1); }}>
                    <ChevronUp size={16} />
                  </IconButton>
                  <IconButton label="move down" className="size-8" disabled={i === queue.length - 1} onClick={(e) => { e.stopPropagation(); usePlayerStore.getState().move(i, i + 1); }}>
                    <ChevronDown size={16} />
                  </IconButton>
                </>
              )}
              <IconButton
                label="remove"
                className={`size-8 ${coarse ? "" : "opacity-0 group-hover:opacity-100"}`}
                onClick={(e) => {
                  e.stopPropagation();
                  usePlayerStore.getState().removeAt(i);
                }}
              >
                <X size={15} />
              </IconButton>
            </div>
          );
        }}
      />
    </div>
  );
}
