import { ChevronDown, ExternalLink } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { InfoLink as Link, InfoText as Text, LabelFacts, ReleaseFacts } from "../api/types";

/** Facts about album and artist from MusicBrainz, Wikipedia and Last.fm (see backend cover/info.go), and about
 * labels from MusicBrainz, Wikipedia and Discogs (cover/label.go). */

function readOpen() {
  try {
    return localStorage.getItem("pafs.about") === "1";
  } catch {
    return false;
  }
}

/** Open or closed, the same for every "about" block (kept in the browser). */
function useAboutOpen(): [boolean, () => void] {
  const [open, setOpen] = useState(readOpen);
  const toggle = () => {
    setOpen(!open);
    try {
      localStorage.setItem("pafs.about", open ? "0" : "1");
    } catch {
      /* blocked */
    }
  };
  return [open, toggle];
}

const year = (d?: string) => d?.slice(0, 4);

function Links({ links }: { links?: Link[] }) {
  if (!links?.length) return null;
  return (
    <div className="mt-1 flex flex-wrap gap-x-3 gap-y-1">
      {links.map((l) => (
        <a key={l.url} href={l.url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 hover:text-accent">
          {l.name} <ExternalLink size={10} />
        </a>
      ))}
    </div>
  );
}

function Summary({ s }: { s?: Text }) {
  if (!s) return null;
  return (
    <p className="mt-1 text-[13px] leading-relaxed text-fg/90">
      {s.text}{" "}
      {s.url ? (
        <a href={s.url} target="_blank" rel="noreferrer noopener" className="text-xs text-muted hover:text-accent">
          ({s.source})
        </a>
      ) : (
        <span className="text-xs text-muted">({s.source})</span>
      )}
    </p>
  );
}

/** The "about" block of the release view: one line closed, intros and links open. */
export function ReleaseInfo({ folderId }: { folderId: number }) {
  const [facts, setFacts] = useState<ReleaseFacts | null>(null);
  useEffect(() => {
    setFacts(null);
    const ctl = new AbortController();
    api.folderInfo(folderId, ctl.signal).then(setFacts, () => {});
    return () => ctl.abort();
  }, [folderId]);
  const [open, toggle] = useAboutOpen();
  if (!facts || (!facts.album && !facts.artist)) return null;
  const { album: al, artist: ar } = facts;
  const line = [
    al?.type?.toLowerCase(),
    al?.firstDate && year(al.firstDate) !== year(al.date) ? `first ${year(al.firstDate)}` : null,
    al?.date,
    al?.country,
    al?.labels?.join(", "),
    (al?.genres?.length ? al.genres : ar?.genres)?.slice(0, 3).join(", "),
  ]
    .filter(Boolean)
    .join(" · ");
  const life = ar && [ar.type?.toLowerCase(), ar.area, ar.begin && `${year(ar.begin)}–${ar.end ? year(ar.end) : ""}`].filter(Boolean).join(" · ");
  return (
    <div className="mt-3 text-xs text-muted">
      <button type="button" onClick={toggle} className="flex w-full min-w-0 items-center gap-1 text-left hover:text-fg" aria-expanded={open}>
        <ChevronDown size={14} className={`shrink-0 transition-transform ${open ? "" : "-rotate-90"}`} />
        <span className="shrink-0 font-medium text-fg">about</span>
        {line && <span className="truncate">· {line}</span>}
      </button>
      {open && (
        <div className="mt-2 grid max-h-[40dvh] gap-3 overflow-y-auto pl-5 pr-1 md:grid-cols-2">
          {al && (
            <div className="min-w-0">
              <div className="font-medium text-fg">{al.title}</div>
              <Summary s={al.summary} />
              <Links links={al.links} />
            </div>
          )}
          {ar && (
            <div className="min-w-0">
              <div className="font-medium text-fg">
                {ar.name}
                {ar.disambiguation && <span className="font-normal text-muted"> ({ar.disambiguation})</span>}
              </div>
              {life && <div>{life}</div>}
              <Summary s={ar.summary} />
              <Links links={ar.links} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** The "about" block of a label folder or label page: one line closed, intro, parent label and links open. */
export function LabelInfo({ labelId, className = "" }: { labelId: number; className?: string }) {
  const [facts, setFacts] = useState<LabelFacts | null>(null);
  useEffect(() => {
    setFacts(null);
    const ctl = new AbortController();
    api.labelInfo(labelId, ctl.signal).then(setFacts, () => {});
    return () => ctl.abort();
  }, [labelId]);
  const [open, toggle] = useAboutOpen();
  if (!facts?.name) return null;
  const f = facts;
  const life = f.begin ? (f.end ? `${year(f.begin)}–${year(f.end)}` : `since ${year(f.begin)}`) : null;
  const line = [
    f.type?.toLowerCase(),
    f.area,
    life,
    f.labelCode ? `LC ${String(f.labelCode).padStart(5, "0")}` : null,
    f.genres?.slice(0, 3).join(", "),
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <div className={`text-xs text-muted ${className}`}>
      <button type="button" onClick={toggle} className="flex w-full min-w-0 items-center gap-1 text-left hover:text-fg" aria-expanded={open}>
        <ChevronDown size={14} className={`shrink-0 transition-transform ${open ? "" : "-rotate-90"}`} />
        <span className="shrink-0 font-medium text-fg">about</span>
        {line && <span className="truncate">· {line}</span>}
      </button>
      {open && (
        <div className="mt-2 max-h-[40dvh] overflow-y-auto pl-5 pr-1">
          <div className="max-w-3xl">
            <div className="font-medium text-fg">
              {f.name}
              {f.disambiguation && <span className="font-normal text-muted"> ({f.disambiguation})</span>}
            </div>
            {f.parent && <div>part of {f.parent}</div>}
            <Summary s={f.summary} />
            <Links links={f.links} />
          </div>
        </div>
      )}
    </div>
  );
}

/** A label logo (a square, white behind the logo); nothing while it loads or when there is none. */
export function LabelLogo({ src, size, className = "" }: { src: string; size: number; className?: string }) {
  // the outcome per src: a cached image may load before an effect could reset the state
  const [seen, setSeen] = useState<{ src: string; ok: boolean } | null>(null);
  const state = seen?.src === src ? (seen.ok ? "ok" : "none") : "load";
  const setState = (s: "ok" | "none") => setSeen({ src, ok: s === "ok" });
  if (state === "none") return null;
  return (
    <img
      src={src}
      alt=""
      draggable={false}
      onLoad={() => setState("ok")}
      onError={() => setState("none")}
      style={{ width: size, height: size }}
      className={`shrink-0 rounded-md border border-line object-cover ${className} ${state === "ok" ? "" : "invisible absolute"}`}
    />
  );
}
