import { Disc3, ListChecks, Music, Play } from "lucide-react";
import { useState } from "react";
import { Link, useLocation } from "wouter";
import { api } from "../api/client";
import type { ListImport as Result } from "../api/types";
import { number } from "../lib/format";
import { useAppStore } from "../stores/app";
import { usePlayerStore } from "../stores/player";
import { button, Sheet } from "./PlaylistDialogs";
import { Spinner } from "./ui";

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/**
 * A list from a web page (a year's best, a chart) as a playlist: copy the whole page there
 * (ctrl+a, ctrl+c), paste it here. The server keeps the entries it finds in the collection.
 */
export function ListImportDialog({ onClose, saved }: { onClose(): void; saved(): void }) {
  const notify = useAppStore((s) => s.notify);
  const [, navigate] = useLocation();
  const [text, setText] = useState("");
  const [res, setRes] = useState<Result | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [keep, setKeep] = useState(true);

  const match = async (t: string) => {
    if (!t.trim()) return;
    setBusy(true);
    try {
      const r = await api.importList(t);
      setRes(r);
      setName(r.name);
    } catch (e) {
      notify(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!res || !name.trim()) return;
    setBusy(true);
    try {
      const p = await api.createPlaylist({ name: name.trim(), trackIds: res.trackIds });
      if (keep && res.missing.length) {
        await api.addWanted(res.missing, p.name, p.id);
        notify(`saved: ${p.name} · ${number(res.missing.length)} on the wanted list`);
      } else notify(`saved: ${p.name}`);
      saved();
      onClose();
      navigate(`/playlists/${p.id}`);
    } catch (e) {
      notify(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const play = async () => {
    if (!res) return;
    // the found releases' and tracks' tracks, in the list's order
    try {
      const rel = res.found.flatMap((h) => (h.release ? [h.release.id] : []));
      const all = [...(rel.length ? await api.generatorTracks(rel) : []), ...res.found.flatMap((h) => (h.track ? [h.track] : []))];
      const byId = new Map(all.map((t) => [t.id, t]));
      const queue = res.trackIds.flatMap((id) => byId.get(id) ?? []);
      if (queue.length) usePlayerStore.getState().playTracks(queue, 0, false);
    } catch (e) {
      notify(errText(e));
    }
  };

  return (
    <Sheet title="import list" onClose={onClose}>
      {!res ? (
        <div className="grid gap-2">
          <p className="text-xs text-muted">
            open the list in the browser (a year's best, a chart), copy the whole page – ctrl+a, ctrl+c – and paste it here.
            what is in the collection is kept, the rest of the page drops out.
          </p>
          <textarea
            autoFocus
            value={text}
            onChange={(e) => setText(e.target.value)}
            onPaste={(e) => {
              const t = e.clipboardData.getData("text");
              if (t.trim()) {
                e.preventDefault();
                setText(t);
                match(t);
              }
            }}
            placeholder="paste the page (ctrl+v)"
            className="h-40 w-full resize-none rounded-md border border-line bg-elev p-2 font-mono text-xs outline-none focus:border-accent"
          />
          <div className="flex justify-end">
            <button type="button" className={button} disabled={busy || !text.trim()} onClick={() => match(text)}>
              {busy && <Spinner className="size-3.5" />} match
            </button>
          </div>
        </div>
      ) : (
        <div className="grid gap-3">
          <div className="text-xs text-muted">
            {number(res.found.length)} found · {number(res.trackIds.length)} tracks
            {res.missing.length > 0 && ` · ${number(res.missing.length)} not in the collection`}
          </div>
          {res.found.length > 0 && (
            <form
              className="flex gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                save();
              }}
            >
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                className="h-9 min-w-0 flex-1 rounded-md border border-line bg-elev px-2 text-sm outline-none focus:border-accent"
                aria-label="name"
              />
              <button type="button" className={button} onClick={play} disabled={busy} aria-label="play">
                <Play size={14} />
              </button>
              <button type="submit" className={button} disabled={busy || !name.trim() || !res.trackIds.length}>
                {busy && <Spinner className="size-3.5" />} save playlist
              </button>
            </form>
          )}
          {res.found.length > 0 && res.missing.length > 0 && (
            <label className="flex items-center gap-2 text-xs text-muted">
              <input type="checkbox" checked={keep} onChange={(e) => setKeep(e.target.checked)} />
              keep the {number(res.missing.length)} missing on the wanted list (shown with the playlist)
            </label>
          )}
          <div className="grid gap-0.5">
            {res.found.map((h) => (
              <div key={`${h.line}-${h.release?.id ?? h.track?.id}`} className="flex min-w-0 items-center gap-2 text-xs">
                {h.release ? <Disc3 size={13} className="shrink-0 text-muted" /> : <Music size={13} className="shrink-0 text-muted" />}
                {h.release ? (
                  <Link href={`/f/${h.release.id}`} onClick={onClose} className="min-w-0 truncate font-mono hover:text-accent" title={h.entry}>
                    {h.release.name}
                  </Link>
                ) : (
                  <Link href={`/f/${h.track!.releaseId}`} onClick={onClose} className="min-w-0 truncate hover:text-accent" title={h.track!.release}>
                    {h.track!.artist ? `${h.track!.artist} – ` : ""}
                    {h.track!.title}
                  </Link>
                )}
              </div>
            ))}
            {res.found.length === 0 && <div className="py-4 text-center text-sm text-muted">nothing of the list in the collection</div>}
          </div>
          {res.missing.length > 0 && (
            <details className="text-xs">
              <summary className="cursor-pointer text-muted">not in the collection</summary>
              <div className="mt-1 grid gap-0.5 pl-4 text-muted">
                {res.missing.map((m, i) => (
                  <div key={i} className="truncate">
                    {m.artist} – {m.title}
                  </div>
                ))}
              </div>
              <button
                type="button"
                className={`${button} mt-2`}
                disabled={busy}
                onClick={() =>
                  api.addWanted(res.missing, name.trim() || res.name).then(
                    (r) => notify(`${number(r.added)} added to wanted`),
                    (e) => notify(errText(e)),
                  )
                }
              >
                <ListChecks size={14} /> add to wanted
              </button>
            </details>
          )}
          <div>
            <button
              type="button"
              className={button}
              onClick={() => {
                setRes(null);
                setText("");
              }}
            >
              another list
            </button>
          </div>
        </div>
      )}
    </Sheet>
  );
}
