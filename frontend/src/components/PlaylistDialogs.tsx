import { X } from "lucide-react";
import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { api } from "../api/client";
import type { Playlist } from "../api/types";
import { number } from "../lib/format";
import { useAppStore } from "../stores/app";

const input = "h-10 w-full rounded-md border border-line bg-bg px-3 font-mono text-sm outline-none focus:border-accent";
export const button =
  "inline-flex h-9 items-center justify-center gap-1.5 rounded-md border border-line px-3 font-mono text-xs hover:bg-elev disabled:opacity-50";
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** Bottom sheet like the cast picker. */
export function Sheet({ title, onClose, children }: { title: string; onClose(): void; children: ReactNode }) {
  useEffect(() => {
    const key = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-[60] flex flex-col justify-end bg-black/50" onClick={onClose} role="dialog" aria-label={title}>
      <div className="mx-auto w-full max-w-lg rounded-t-2xl border-t border-line bg-panel pb-safe" onClick={(e) => e.stopPropagation()}>
        <div className="mx-auto mt-2 h-1 w-10 rounded-full bg-line" />
        <div className="flex items-center gap-2 px-4 pb-1 pt-3">
          <div className="flex-1 text-[15px] font-semibold">{title}</div>
          <button type="button" aria-label="close" onClick={onClose} className="rounded-full p-1 text-muted">
            <X size={18} />
          </button>
        </div>
        <div className="max-h-[70vh] overflow-y-auto px-4 pb-4">{children}</div>
      </div>
    </div>
  );
}

/** A name, then save (new playlist, rename, smart playlist). */
export function NameDialog({ title, initial = "", action = "save", onSave, onClose }: {
  title: string;
  initial?: string;
  action?: string;
  onSave(name: string): Promise<void>;
  onClose(): void;
}) {
  const [name, setName] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      await onSave(name.trim());
      onClose();
    } catch (x) {
      setErr(errText(x));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet title={title} onClose={onClose}>
      <form onSubmit={submit} className="flex gap-2 pt-2">
        <input className={input} placeholder="name" value={name} onChange={(e) => setName(e.target.value)} maxLength={200} required autoFocus />
        <button type="submit" className={`${button} h-10`} disabled={busy || !name.trim()}>
          {action}
        </button>
      </form>
      {err && <div className="pt-2 text-xs text-red-500">{err}</div>}
    </Sheet>
  );
}

/** Save tracks as a new static playlist, or replace / append to an existing one. */
export function SavePlaylistDialog({ trackIds, onClose }: { trackIds: () => number[] | Promise<number[]>; onClose(): void }) {
  const notify = useAppStore((s) => s.notify);
  const [lists, setLists] = useState<Playlist[] | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    const ac = new AbortController();
    api.playlists()(null, ac.signal).then((p) => setLists(p.items.filter((l) => !l.rules)), () => setLists([]));
    return () => ac.abort();
  }, []);
  const [ids, setIds] = useState<number[]>([]);
  useEffect(() => {
    Promise.resolve(trackIds()).then((v) => setIds(v.slice(0, 5000)), (e) => setErr(errText(e)));
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  const run = async (fn: () => Promise<Playlist>, msg: (p: Playlist) => string) => {
    setBusy(true);
    setErr("");
    try {
      const p = await fn();
      notify(msg(p));
      onClose();
    } catch (x) {
      setErr(errText(x));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet title="save as playlist" onClose={onClose}>
      <div className="pb-2 font-mono text-xs text-muted">{number(ids.length)} tracks</div>
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          run(() => api.createPlaylist({ name: name.trim(), trackIds: ids }), (p) => `saved: ${p.name}`);
        }}
      >
        <input className={input} placeholder="new playlist" value={name} onChange={(e) => setName(e.target.value)} maxLength={200} autoFocus />
        <button type="submit" className={`${button} h-10`} disabled={busy || !name.trim() || !ids.length}>
          save
        </button>
      </form>
      {err && <div className="pt-2 text-xs text-red-500">{err}</div>}
      {lists && lists.length > 0 && (
        <>
          <div className="pb-1 pt-4 text-xs text-muted">or into an existing playlist</div>
          {lists.map((l) => (
            <div key={l.id} className="flex items-center gap-2 border-b border-line/60 py-2">
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm">{l.name}</div>
                <div className="font-mono text-[11px] text-muted">{number(l.tracks)} tracks</div>
              </div>
              <button type="button" className={button} disabled={busy} onClick={() => run(() => api.setPlaylistTracks(l.id, ids), (p) => `replaced: ${p.name}`)}>
                replace
              </button>
              <button type="button" className={button} disabled={busy} onClick={() => run(() => api.setPlaylistTracks(l.id, ids, true), (p) => `appended: ${p.name}`)}>
                append
              </button>
            </div>
          ))}
        </>
      )}
    </Sheet>
  );
}
