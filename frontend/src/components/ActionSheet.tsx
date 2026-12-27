import { Check, Disc3, Download, FolderOpen, Heart, ListEnd, ListPlus, Play, RotateCcw, Shuffle, SkipBack, Sparkles, Tag, User, X } from "lucide-react";
import type { ReactNode } from "react";
import { useLocation } from "wouter";
import { mayDownload, startDownload } from "../lib/download";
import { playBook } from "../player/resume";
import { useAppStore } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";
import { usePlayerStore } from "../stores/player";
import { ReleaseName, playFolder } from "./rows";

function Action({ icon, label, onClick }: { icon: ReactNode; label: string; onClick(): void }) {
  return (
    <button type="button" onClick={onClick} className="flex h-12 w-full items-center gap-4 rounded-lg px-3 text-left text-[15px] active:bg-elev">
      <span className="text-muted">{icon}</span>
      {label}
    </button>
  );
}

/** Bottom sheet with the actions for a release or track (⋮ button or long press). */
export function ActionSheet() {
  const sheet = useAppStore((s) => s.sheet);
  const close = () => useAppStore.getState().openSheet(null);
  const favFolders = useAppStore((s) => s.favFolders);
  const favTracks = useAppStore((s) => s.favTracks);
  const ai = useAppStore((s) => s.ai?.enabled);
  const canDownload = useAppStore((s) => mayDownload(s.user));
  const bookLibs = useAudiobooks((s) => s.ids);
  const progress = useAudiobooks((s) => s.progress);
  const [, navigate] = useLocation();
  if (!sheet) return null;
  const run = (fn: () => void) => () => {
    close();
    fn();
  };
  const notify = useAppStore.getState().notify;
  const toggleFav = useAppStore.getState().toggleFavorite;

  let title: ReactNode;
  let actions: ReactNode;
  if (sheet.kind === "folder") {
    const f = sheet.folder;
    const fav = favFolders.has(f.id);
    title = f.isRelease ? <ReleaseName name={f.name} /> : f.name;
    const book = f.isRelease && bookLibs.has(f.libraryId);
    const p = book ? progress.get(f.id) : undefined;
    const books = useAudiobooks.getState();
    const saved = (action: Promise<void>, done: string) => action.then(() => notify(done), (e: Error) => notify(e.message));
    actions = book ? (
      <>
        <Action icon={<Play size={20} />} label={p && !p.finished && p.elapsedMs > 0 ? "resume" : "play"} onClick={run(() => playBook(f, "resume"))} />
        <Action icon={<SkipBack size={20} />} label="play from start" onClick={run(() => playBook(f, "start"))} />
        {!p?.finished && <Action icon={<Check size={20} />} label="mark as finished" onClick={run(() => saved(books.markFinished(f.id), "marked as finished"))} />}
        {p && <Action icon={<RotateCcw size={20} />} label="reset progress" onClick={run(() => saved(books.reset(f.id), "progress reset"))} />}
        <Action
          icon={<Heart size={20} fill={fav ? "currentColor" : "none"} />}
          label={fav ? "unfavorite" : "favorite"}
          onClick={run(() => toggleFav("folders", f.id))}
        />
        <Action icon={<FolderOpen size={20} />} label="open dir" onClick={run(() => navigate(`/f/${f.id}`))} />
        {canDownload && <Action icon={<Download size={20} />} label="download (zip)" onClick={run(() => startDownload("release", f.id))} />}
      </>
    ) : (
      <>
        <Action icon={<Play size={20} />} label="play" onClick={run(() => playFolder(f))} />
        <Action icon={<Shuffle size={20} />} label="shuffle" onClick={run(() => playFolder(f, "shuffle"))} />
        <Action icon={<ListEnd size={20} />} label="play next" onClick={run(() => playFolder(f, "next"))} />
        <Action icon={<ListPlus size={20} />} label="add to queue" onClick={run(() => playFolder(f, "enqueue"))} />
        <Action
          icon={<Heart size={20} fill={fav ? "currentColor" : "none"} />}
          label={fav ? "unfavorite" : "favorite"}
          onClick={run(() => toggleFav("folders", f.id))}
        />
        <Action icon={<FolderOpen size={20} />} label="open dir" onClick={run(() => navigate(`/f/${f.id}`))} />
        {canDownload && f.isRelease && <Action icon={<Download size={20} />} label="download (zip)" onClick={run(() => startDownload("release", f.id))} />}
        {ai && <Action icon={<Sparkles size={20} />} label="similar releases" onClick={run(() => navigate(`/similar/folders/${f.id}`))} />}
        {f.labelId && f.label && <Action icon={<Tag size={20} />} label={`label: ${f.label}`} onClick={run(() => navigate(`/labels/${f.labelId}`))} />}
        {f.artistId && f.artist && <Action icon={<User size={20} />} label={`artist: ${f.artist}`} onClick={run(() => navigate(`/artists/${f.artistId}`))} />}
      </>
    );
  } else {
    const t = sheet.track;
    const fav = favTracks.has(t.id);
    title = (
      <>
        <span className="font-sans text-[15px] font-semibold">{t.title}</span>
        {t.artist && <span className="block font-sans text-muted">{t.artist}</span>}
      </>
    );
    actions = (
      <>
        {sheet.play && <Action icon={<Play size={20} />} label="play from here" onClick={run(sheet.play)} />}
        <Action
          icon={<ListEnd size={20} />}
          label="play next"
          onClick={run(() => {
            usePlayerStore.getState().playNext([t]);
            notify("playing next");
          })}
        />
        <Action
          icon={<ListPlus size={20} />}
          label="add to queue"
          onClick={run(() => {
            usePlayerStore.getState().enqueue([t]);
            notify("added to queue");
          })}
        />
        <Action
          icon={<Heart size={20} fill={fav ? "currentColor" : "none"} />}
          label={fav ? "unfavorite" : "favorite"}
          onClick={run(() => toggleFav("tracks", t.id))}
        />
        <Action icon={<Disc3 size={20} />} label="go to release" onClick={run(() => navigate(`/f/${t.releaseId}`))} />
        {canDownload && <Action icon={<Download size={20} />} label="download" onClick={run(() => startDownload("track", t.id))} />}
        {ai && <Action icon={<Sparkles size={20} />} label="similar tracks" onClick={run(() => navigate(`/similar/tracks/${t.id}`))} />}
      </>
    );
  }

  return (
    <div className="fixed inset-0 z-[55] flex flex-col justify-end bg-black/50" onClick={close} role="dialog" aria-label="actions">
      <div className="mx-auto w-full max-w-lg rounded-t-2xl border-t border-line bg-panel pb-safe" onClick={(e) => e.stopPropagation()}>
        <div className="mx-auto mt-2 h-1 w-10 rounded-full bg-line" />
        <div className="flex items-start gap-2 px-4 pb-2 pt-3">
          <div className="min-w-0 flex-1 break-all font-mono text-[12.5px] leading-snug">{title}</div>
          <button type="button" aria-label="close" onClick={close} className="rounded-full p-1 text-muted">
            <X size={18} />
          </button>
        </div>
        <div className="px-2 pb-3">{actions}</div>
      </div>
    </div>
  );
}
