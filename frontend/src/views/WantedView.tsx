import { Check, Disc3, Music, Play, Plus, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { Link } from "wouter";
import { api } from "../api/client";
import type { WantedItem } from "../api/types";
import { button } from "../components/PlaylistDialogs";
import { playFolder } from "../components/rows";
import { Empty, IconButton, Spinner } from "../components/ui";
import { ago, number } from "../lib/format";
import { useAppStore } from "../stores/app";
import { useWantedNew } from "../stores/wanted";
import { PageTitle } from "./views";

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));
const notify = (m: string) => useAppStore.getState().notify(m);


/** "Artist – Title" (or "Artist - Title") lines as entries. */
export function parseLines(text: string) {
  return text
    .split("\n")
    .map((l) => l.trim().replace(/^\d{1,3}[.)]\s+/, ""))
    .map((l) => l.match(/^(.+?)\s+(?:-{1,2}|–|—)\s+(.+)$/))
    .flatMap((m) => (m ? [{ artist: m[1].trim(), title: m[2].trim() }] : []));
}

function AddForm({ added }: { added(): void }) {
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const entries = parseLines(text);
  const add = async () => {
    setBusy(true);
    try {
      const r = await api.addWanted(entries);
      notify(`${number(r.added)} added`);
      setText("");
      added();
    } catch (e) {
      notify(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="grid gap-1.5">
      <textarea
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder="artist – title (one per line)"
        rows={Math.min(6, Math.max(1, text.split("\n").length))}
        className="w-full resize-none rounded-md border border-line bg-elev p-2 font-mono text-xs outline-none focus:border-accent"
      />
      {text.trim() && (
        <div className="flex items-center justify-end gap-2 text-xs text-muted">
          {entries.length === 0 ? "no “artist – title” line yet" : `${number(entries.length)} entries`}
          <button type="button" className={button} disabled={busy || !entries.length} onClick={add}>
            {busy ? <Spinner className="size-3.5" /> : <Plus size={14} />} add
          </button>
        </div>
      )}
    </div>
  );
}

function Row({ it, remove }: { it: WantedItem; remove(): void }) {
  const found = it.release || it.track;
  return (
    <div className="group flex items-center gap-2 rounded-md px-2 py-1.5 hover:bg-elev">
      <span className={`shrink-0 ${found ? "text-accent" : "text-muted"}`}>
        {found ? <Check size={15} /> : it.track ? <Music size={15} /> : <Disc3 size={15} />}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 text-sm">
          <span className="truncate">
            {it.artist} – {it.title}
          </span>
          {it.new && <span className="shrink-0 rounded-full bg-accent px-1.5 text-[10px] font-semibold text-accent-fg">new</span>}
        </div>
        <div className="truncate font-mono text-[11px] text-muted">
          {it.release ? (
            <Link href={`/f/${it.release.id}`} className="hover:text-accent">
              {it.release.name}
            </Link>
          ) : it.track ? (
            <Link href={`/f/${it.track.releaseId}`} className="hover:text-accent">
              {it.track.title} · {it.track.release}
            </Link>
          ) : (
            <>
              {it.source &&
                (it.playlistId ? (
                  <Link href={`/playlists/${it.playlistId}`} className="hover:text-accent">
                    {it.source}
                  </Link>
                ) : (
                  it.source
                ))}
              {it.source && " · "}
              {ago(it.createdAt)}
            </>
          )}
        </div>
      </div>
      {it.release && (
        <IconButton label="play" className="size-8" onClick={() => playFolder({ id: it.release!.id, name: it.release!.name })}>
          <Play size={14} fill="currentColor" />
        </IconButton>
      )}
      <IconButton label="remove" className="size-8 opacity-60 group-hover:opacity-100" onClick={remove}>
        <X size={15} />
      </IconButton>
    </div>
  );
}

/** The wanted list: what is missing; found entries come first once a scan brought them in. */
export function WantedView() {
  const [items, setItems] = useState<WantedItem[] | null>(null);
  const load = useCallback(() => {
    api.wanted().then(
      (r) => {
        setItems(r.items);
        useWantedNew.setState({ n: 0 });
      },
      (e) => {
        notify(errText(e));
        setItems([]);
      },
    );
  }, []);
  useEffect(load, [load]);
  const found = items?.filter((i) => i.release || i.track) ?? [];
  const open = items?.filter((i) => !i.release && !i.track) ?? [];
  const remove = (it: WantedItem) =>
    api.deleteWanted(it.id).then(() => setItems((l) => l?.filter((x) => x.id !== it.id) ?? null), (e) => notify(errText(e)));
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <PageTitle sub={items && `${number(open.length)} missing · ${number(found.length)} found`}>wanted</PageTitle>
      <div className="mx-auto grid w-full max-w-3xl gap-5 px-4 pb-10">
        <AddForm added={load} />
        {!items && <Spinner className="mx-auto mt-8" />}
        {items && !items.length && <Empty>nothing wanted · add entries here or from “import list” under playlists</Empty>}
        {found.length > 0 && (
          <section>
            <div className="mb-1 flex items-center gap-2">
              <h2 className="flex-1 text-sm font-semibold">found</h2>
              <button
                type="button"
                className={button}
                onClick={() => api.clearFoundWanted().then(load, (e) => notify(errText(e)))}
                title="remove the found entries from the list"
              >
                <Trash2 size={13} /> clear found
              </button>
            </div>
            {found.map((it) => (
              <Row key={it.id} it={it} remove={() => remove(it)} />
            ))}
          </section>
        )}
        {open.length > 0 && (
          <section>
            <h2 className="mb-1 text-sm font-semibold">missing</h2>
            <p className="mb-1 text-xs text-muted">checked against the collection each time this list opens.</p>
            {open.map((it) => (
              <Row key={it.id} it={it} remove={() => remove(it)} />
            ))}
          </section>
        )}
      </div>
    </div>
  );
}
