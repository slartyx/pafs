import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { SeriesGenre as SeriesGenreT } from "../api/types";
import { useAppStore } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";

/** The genres the server works out for audiobooks (api/metadata.go), offered when setting one by hand. */
export const BOOK_GENRES = [
  "Abenteuer", "Biografie", "Comedy & Humor", "Erotik", "Fantasy", "Historisch", "Horror",
  "Kinder & Jugend", "Krimi", "Roman", "Sachbuch & Ratgeber", "Sci-Fi", "Thriller",
];

/**
 * "genre: krimi [change]" for an audiobook series or author. The genre is the most common one of its
 * books; an admin can set it by hand for the whole series (also the books added later) or go back
 * to the worked out one ("auto").
 */
export function SeriesGenre({ seriesKey, className = "" }: { seriesKey: string; className?: string }) {
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const notify = useAppStore((s) => s.notify);
  const genreRev = useAudiobooks((s) => s.genreRev);
  const [g, setG] = useState<SeriesGenreT | null>(null);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let alive = true;
    api.seriesGenre(seriesKey).then(
      (x) => alive && setG(x),
      () => alive && setG(null),
    );
    return () => {
      alive = false;
    };
  }, [seriesKey, genreRev]);
  if (!g) return null;

  const save = async (value: string) => {
    setEditing(false);
    if (value === (g.manual ? g.genre : "")) return;
    setBusy(true);
    try {
      const next = value ? await api.setSeriesGenre(seriesKey, value) : await api.resetSeriesGenre(seriesKey);
      setG(next);
      useAudiobooks.getState().genresChanged();
      notify(value ? `${next.name}: ${next.genre.toLowerCase()} for ${next.books} audiobooks` : `${next.name}: genre worked out again`);
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const choices = g.genre && !BOOK_GENRES.includes(g.genre) ? [...BOOK_GENRES, g.genre] : BOOK_GENRES;
  return (
    <span className={`inline-flex min-w-0 items-center gap-1.5 font-mono text-xs ${className}`}>
      <span className="text-muted">genre:</span>
      {editing ? (
        <select
          autoFocus
          aria-label="genre of this series"
          value={g.manual ? g.genre : ""}
          onChange={(e) => save(e.target.value)}
          onBlur={() => setEditing(false)}
          className="h-6 max-w-44 rounded border border-line bg-bg px-1 text-xs outline-none focus:border-accent"
        >
          <option value="">auto (worked out)</option>
          {choices.map((c) => (
            <option key={c} value={c}>
              {c.toLowerCase()}
            </option>
          ))}
        </select>
      ) : (
        <span
          className={`truncate ${g.manual ? "text-accent" : ""}`}
          title={g.manual ? `set by hand for all ${g.books} audiobooks of this series` : "worked out from tags, names and itunes"}
        >
          {g.genre ? g.genre.toLowerCase() : "none"}
          {g.manual && " (set)"}
        </span>
      )}
      {admin && !editing && (
        <button type="button" disabled={busy} onClick={() => setEditing(true)} className="shrink-0 text-muted hover:text-accent disabled:opacity-50">
          [change]
        </button>
      )}
    </span>
  );
}
