import { ExternalLink, ImageOff, ImagePlus, Images, Link2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import { useAppStore } from "../stores/app";
import { IconButton, Spinner } from "./ui";

interface Pick {
  id: string;
  source: string;
  title: string;
  current: boolean;
}

/**
 * The Google image search for a release: artist and album as phrases (the album without label,
 * catalog number or format, as the cover search asks), large square images – they are covers
 * anyway, a word like "cover" would add cover versions and fan art.
 */
function googleImages(artist?: string | null, album?: string | null) {
  const q = [artist, album]
    .map((s) => s?.replace(/_/g, " ").replace(/"/g, "").trim())
    .filter(Boolean)
    .map((s) => `"${s}"`)
    .join(" ");
  return `https://www.google.com/search?tbm=isch&tbs=${encodeURIComponent("iar:s,isz:l")}&q=${encodeURIComponent(q)}`;
}

/**
 * The cover big; admins can search other covers (the images in the release dir and what the online
 * sources offer) and pick one, or add one by hand: an image URL, a file or a pasted image (with a
 * link to the Google image search). cover is null when the release has none yet.
 */
export function CoverViewer({ folderId, cover, artist, album, onClose, onPicked }: {
  folderId: number;
  cover: string | null;
  artist?: string | null;
  album?: string | null;
  onClose(): void;
  onPicked(): void;
}) {
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const notify = useAppStore((s) => s.notify);
  // what the cover search asks for (the cleaned title); artist / album of the caller until then
  const [query, setQuery] = useState<{ artist: string; title: string } | null>(null);
  useEffect(() => {
    if (admin) api.coverQuery(folderId).then(setQuery, () => {});
  }, [admin, folderId]);
  const [picks, setPicks] = useState<Pick[] | null>(null);
  const [problems, setProblems] = useState<string[]>([]);
  const [searching, setSearching] = useState(false);
  const [broken, setBroken] = useState<Set<string>>(new Set());
  const [saving, setSaving] = useState<string | null>(null);
  const [url, setUrl] = useState("");
  const [adding, setAdding] = useState(false);
  const file = useRef<HTMLInputElement>(null);

  // a cover added by hand: done like a pick
  const add = async (image: Blob | string) => {
    setAdding(true);
    try {
      await api.coverUpload(folderId, image);
      notify("cover changed");
      onPicked();
      onClose();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setAdding(false);
    }
  };
  // ctrl+v of a copied image (or an image address) adds it
  useEffect(() => {
    if (!admin) return;
    const onPaste = (e: ClipboardEvent) => {
      const img = [...(e.clipboardData?.files ?? [])].find((f) => f.type.startsWith("image/"));
      if (img) {
        e.preventDefault();
        add(img);
        return;
      }
      const text = e.clipboardData?.getData("text")?.trim();
      if (text && /^https?:\/\//.test(text) && !(e.target instanceof HTMLInputElement)) {
        e.preventDefault();
        add(text);
      }
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [admin, folderId]);

  // keys stay here: Escape closes, the list below does not see them
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey) return;
      e.stopImmediatePropagation();
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);

  const search = async () => {
    setSearching(true);
    try {
      const r = await api.coverCandidates(folderId);
      setPicks(r.items);
      setProblems(r.problems);
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setSearching(false);
    }
  };
  useEffect(() => {
    if (admin && !cover) search(); // no cover yet: straight to the search
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pick = async (p: Pick) => {
    setSaving(p.id);
    try {
      await api.coverPick(folderId, p.id);
      notify("cover changed");
      onPicked();
      onClose();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setSaving(null);
    }
  };

  const shown = picks?.filter((p) => !broken.has(p.id)) ?? [];
  return (
    <div className="fixed inset-0 z-50 flex flex-col bg-black/85 pt-safe pb-safe" role="dialog" aria-label="cover" onClick={onClose}>
      <div className="flex shrink-0 items-center justify-end gap-1 p-2 text-white" onClick={(e) => e.stopPropagation()}>
        <IconButton label="close (esc)" onClick={onClose} className="text-white">
          <X size={22} />
        </IconButton>
      </div>
      <div className="flex min-h-0 flex-1 flex-col items-center gap-4 overflow-y-auto px-4 pb-6">
        {admin && (
          // the two ways to another cover, one above the other: a found one to pick, or one by hand
          <div className="flex w-full max-w-4xl flex-col items-start gap-2 text-sm text-white" onClick={(e) => e.stopPropagation()}>
            <button
              type="button"
              onClick={search}
              disabled={searching}
              className="inline-flex h-9 items-center gap-2 rounded-full border border-white/30 px-4 hover:border-white"
            >
              {searching ? <Spinner className="size-4" /> : <Images size={16} />} other covers
            </button>
            <span className="pl-4 text-xs text-white/50">or</span>
            <div className="flex w-full flex-wrap items-center gap-2">
              <a
                href={query ? googleImages(query.artist, query.title) : googleImages(artist, album)}
                target="_blank"
                rel="noreferrer noopener"
                className="inline-flex h-9 items-center gap-1.5 rounded-full border border-white/30 px-3 hover:border-white"
                title="opens Google images; copy an image (or its address) and paste it here"
              >
                google images <ExternalLink size={13} />
              </a>
              <form
                className="flex min-w-0 flex-1 items-center gap-1"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (url.trim()) add(url.trim());
                }}
              >
                <input
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                  placeholder="image url – or paste an image (ctrl+v)"
                  className="h-9 min-w-0 flex-1 rounded-full border border-white/30 bg-black/40 px-3 text-sm text-white outline-none placeholder:text-white/40 focus:border-white"
                />
                <button type="submit" disabled={adding || !url.trim()} className="inline-flex h-9 items-center gap-1.5 rounded-full border border-white/30 px-3 hover:border-white disabled:opacity-40">
                  {adding ? <Spinner className="size-4" /> : <Link2 size={14} />} use
                </button>
              </form>
              <button
                type="button"
                onClick={() => file.current?.click()}
                disabled={adding}
                className="inline-flex h-9 items-center gap-1.5 rounded-full border border-white/30 px-3 hover:border-white disabled:opacity-40"
              >
                <ImagePlus size={14} /> file
              </button>
              <input
                ref={file}
                type="file"
                accept="image/*"
                className="hidden"
                onChange={(e) => {
                  const f = e.target.files?.[0];
                  if (f) add(f);
                  e.target.value = "";
                }}
              />
            </div>
          </div>
        )}
        {cover ? (
          <img
            src={cover}
            alt=""
            onClick={(e) => e.stopPropagation()}
            className={`w-auto rounded-lg object-contain ${picks ? "max-h-[40vh]" : "max-h-full"} max-w-full`}
          />
        ) : (
          !picks && !searching && (
            <div className="flex flex-col items-center gap-2 py-16 text-sm text-white/70">
              <ImageOff size={40} /> no cover
            </div>
          )
        )}
        {picks && (
          <div className="w-full max-w-4xl" onClick={(e) => e.stopPropagation()}>
            {problems.map((p) => (
              <div key={p} className="mb-2 text-xs text-white/60">
                {p}
              </div>
            ))}
            {shown.length === 0 && !searching ? (
              <div className="py-6 text-center text-sm text-white/70">no other covers found</div>
            ) : (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
                {shown.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    disabled={!!saving}
                    onClick={() => pick(p)}
                    className={`group flex flex-col gap-1 rounded-lg p-1 text-left ${p.current ? "ring-2 ring-accent" : "hover:bg-white/10"}`}
                    title={p.current ? "current cover" : "use this cover"}
                  >
                    <div className="relative aspect-square w-full overflow-hidden rounded-md bg-white/5">
                      <img
                        src={`/api/cover-picks/${p.id}`}
                        alt=""
                        loading="lazy"
                        className="size-full object-cover"
                        onError={() => setBroken((b) => new Set(b).add(p.id))}
                      />
                      {saving === p.id && (
                        <div className="absolute inset-0 flex items-center justify-center bg-black/50">
                          <Spinner />
                        </div>
                      )}
                    </div>
                    <span className="truncate font-mono text-[11px] text-white/80">{p.title}</span>
                    <span className="text-[10px] text-white/50">
                      {p.source}
                      {p.current && " · current"}
                    </span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
