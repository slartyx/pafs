import { Sparkles } from "lucide-react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api, type PageFetcher } from "../api/client";
import type { AiResult, Folder, Track } from "../api/types";
import { FolderList, TrackList } from "../components/lists";
import { IconButton } from "../components/ui";
import { Empty, Spinner } from "../components/ui";
import { number } from "../lib/format";
import { AZ, DATE, sortFolders, sortTracks, useListSort, type SortOption } from "../lib/sort";
import { useAppStore } from "../stores/app";
import { PageTitle, Tabs } from "./views";

// AI search on CLAP vectors: describe a sound in words, or find what sounds like a track or a
// release. Results are fixed lists (no paging): the closest 60 tracks and 40 releases.

const fixed = <T,>(items: T[]): PageFetcher<T> => async () => ({ items, next: null });

const EXAMPLES = ["dark rolling techno with dubby chords", "deep house with female vocals", "melodic progressive trance", "minimal with crisp percussion", "ambient pads, no drums"];

/** "Only 200 of 207,969 tracks analysed so far" while the index is incomplete. */
export function AiCoverage() {
  const ai = useAppStore((s) => s.ai);
  if (!ai?.enabled || ai.total === undefined || ai.analyzed === undefined || ai.analyzed >= ai.total - (ai.failed ?? 0)) return null;
  return (
    <div className="mx-4 mb-2 rounded-md border border-line bg-elev px-3 py-2 text-xs text-muted">
      <Sparkles size={12} className="mr-1 inline text-accent" />
      {number(ai.analyzed)} of {number(ai.total)} tracks analysed – ai search only covers these.
    </div>
  );
}

function Results({ res, keyBase, emptyHint }: { res: AiResult; keyBase: string; emptyHint: string }) {
  const [tab, setTab] = useState<"releases" | "tracks">("releases");
  // rank: closest first
  const options: SortOption[] = [["rank", "rank"], AZ, DATE];
  const [sort, setSort] = useListSort("ai", options);
  const sw = { value: sort, options, onChange: setSort };
  const releases = useMemo(() => fixed<Folder>(sortFolders(res.releases, sort)), [res, sort]);
  const tracks = useMemo(() => fixed<Track>(sortTracks(res.tracks, sort)), [res, sort]);
  return (
    <>
      <Tabs<"releases" | "tracks">
        value={tab}
        onChange={setTab}
        tabs={[
          ["releases", `releases ${res.releases.length}`],
          ["tracks", `tracks ${res.tracks.length}`],
        ]}
      />
      {tab === "releases" ? (
        <FolderList key={`r${keyBase}${sort}`} listKey={`ai-r:${sort}:${keyBase}`} fetcher={releases} empty={emptyHint} showPath sort={sw} />
      ) : (
        <TrackList key={`t${keyBase}${sort}`} listKey={`ai-t:${sort}:${keyBase}`} fetcher={tracks} empty={emptyHint} sort={sw} />
      )}
    </>
  );
}

/** Search view in AI mode (/search?q=…&mode=ai). */
export function AiSearch({ q }: { q: string }) {
  const [res, setRes] = useState<{ q: string; r: AiResult } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    setErr(null);
    if (!q) return;
    const ctl = new AbortController();
    api.semantic(q, ctl.signal).then(
      (r) => setRes({ q, r }),
      (e: Error) => e.name !== "AbortError" && setErr(e.message),
    );
    return () => ctl.abort();
  }, [q]);

  if (!q)
    return (
      <div className="px-4 py-6 text-sm text-muted">
        <p className="mb-3">describe a sound, e.g.:</p>
        <div className="flex flex-wrap gap-2">
          {EXAMPLES.map((e) => (
            <Link key={e} href={`/search?q=${encodeURIComponent(e)}&mode=ai`} className="rounded-full border border-line px-3 py-1.5 text-fg hover:border-accent/60">
              {e}
            </Link>
          ))}
        </div>
      </div>
    );
  if (err) return <Empty>{err}</Empty>;
  if (!res || res.q !== q) return <div className="flex justify-center py-16"><Spinner /></div>;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <AiCoverage />
      <Results res={res.r} keyBase={q} emptyHint="nothing analysed yet" />
    </div>
  );
}

/** Mode switch above the search results: by name (text index) or by sound (AI). */
export function SearchModeSwitch({ q, mode }: { q: string; mode: "text" | "ai" }) {
  const ai = useAppStore((s) => s.ai);
  if (!ai?.enabled) return null;
  const href = (m: string) => `/search?q=${encodeURIComponent(q)}${m === "ai" ? "&mode=ai" : ""}`;
  const pill = (m: "text" | "ai", label: ReactNode) => (
    <Link
      href={href(m)}
      replace
      className={`inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs ${mode === m ? "bg-accent text-accent-fg" : "border border-line text-muted hover:text-fg"}`}
    >
      {label}
    </Link>
  );
  return (
    <div className="flex shrink-0 items-center gap-2 px-4 pt-3">
      {pill("text", "names & tags")}
      {pill("ai", <><Sparkles size={12} /> sound (ai)</>)}
    </div>
  );
}

/** /similar/folders/:id and /similar/tracks/:id */
export function SimilarView({ kind, id }: { kind: "folders" | "tracks"; id: number }) {
  const [res, setRes] = useState<AiResult | null>(null);
  const [name, setName] = useState<string>("");
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    const ctl = new AbortController();
    api.similar(kind, id, ctl.signal).then(setRes, (e: Error) => e.name !== "AbortError" && setErr(e.message));
    (kind === "folders" ? api.folder(id, ctl.signal).then((f) => f.name) : api.tracksBatch([id]).then((t) => t[0]?.title ?? "")).then(setName, () => {});
    return () => ctl.abort();
  }, [kind, id]);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle sub={<span className="break-all font-mono">{name}</span>}>
        <Sparkles size={18} className="mr-2 inline text-accent" />
        sounds like
      </PageTitle>
      {err ? (
        <Empty>{err}</Empty>
      ) : !res ? (
        <div className="flex justify-center py-16"><Spinner /></div>
      ) : res.missing ? (
        <Empty>{kind === "tracks" ? "track" : "dir"} not analysed yet</Empty>
      ) : (
        <>
          <AiCoverage />
          <Results res={res} keyBase={`${kind}${id}`} emptyHint="nothing similar found" />
        </>
      )}
    </div>
  );
}

/** Header button of a folder/release: what sounds like this? (only when AI search is on) */
export function SimilarButton({ folderId }: { folderId: number }) {
  const ai = useAppStore((s) => s.ai?.enabled);
  const [, navigate] = useLocation();
  if (!ai) return null;
  return (
    <IconButton label="similar releases" onClick={() => navigate(`/similar/folders/${folderId}`)}>
      <Sparkles size={18} />
    </IconButton>
  );
}
