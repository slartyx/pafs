import { Trash2 } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { useSearch } from "wouter";
import { api, type PageFetcher } from "../api/client";
import type { Folder, Track } from "../api/types";
import { FolderList, TrackList } from "../components/lists";
import { IconButton, Spinner } from "../components/ui";
import { sortFolders, sortTracks, useListSort, AZ, DATE, type SortOption } from "../lib/sort";
import { useAppStore } from "../stores/app";
import { PageTitle, Tabs } from "./views";

// "recently played" (last 500 plays) and "most played" (mine or everybody's, 7/30/365 days or
// all time, tracks or releases). Fixed lists, no paging.

const fixed = <T,>(items: T[]): PageFetcher<T> => async () => ({ items, next: null });

type Tab = "recent" | "top";
type Scope = "me" | "all";
type Kind = "tracks" | "releases";

function Pills<T extends string | number>({ value, onChange, options }: { value: T; onChange(v: T): void; options: [T, string][] }) {
  return (
    <div className="inline-flex rounded-full bg-elev p-0.5 text-xs">
      {options.map(([v, label]) => (
        <button
          key={String(v)}
          type="button"
          onClick={() => onChange(v)}
          className={`rounded-full px-3 py-1 ${value === v ? "bg-accent text-accent-fg" : "text-muted hover:text-fg"}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

function Recent() {
  const [scope, setScope] = useState<Scope>("me");
  const [items, setItems] = useState<Track[] | null>(null);
  const notify = useAppStore((s) => s.notify);
  const load = (sc: Scope = scope) => api.recentPlays(sc).then(setItems, (e: Error) => (notify(e.message), setItems([])));
  useEffect(() => {
    setItems(null);
    load(scope);
  }, [scope]); // eslint-disable-line react-hooks/exhaustive-deps
  // played: last played first
  const options: SortOption[] = [["played", "played"], AZ, DATE];
  const [sort, setSort] = useListSort("history", options);
  const fetcher = useMemo(() => fixed(sortTracks(items ?? [], sort)), [items, sort]);
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-4 pb-2 text-xs text-muted">
        <Pills<Scope> value={scope} onChange={setScope} options={[["me", "me"], ["all", "all"]]} />
        {items && <span className="flex-1">last {items.length} tracks · a track counts after 30 s of listening</span>}
        {scope === "me" && items && items.length > 0 && (
          <IconButton
            label="clear history"
            className="size-8"
            onClick={async () => {
              if (!confirm("clear your listening history? it also leaves most played.")) return;
              await api.clearPlays().catch((e: Error) => notify(e.message));
              load(scope);
            }}
          >
            <Trash2 size={15} />
          </IconButton>
        )}
      </div>
      {!items ? (
        <div className="flex justify-center py-16"><Spinner /></div>
      ) : (
        <TrackList
          key={`recent:${scope}:${items.length}:${items[0]?.playedAt ?? ""}:${sort}`}
          listKey={`history-recent:${scope}:${sort}:${items[0]?.playedAt ?? ""}`}
          fetcher={fetcher}
          empty="nothing played yet"
          sort={{ value: sort, options, onChange: setSort }}
        />
      )}
    </>
  );
}

function Top() {
  const [scope, setScope] = useState<Scope>("me");
  const [days, setDays] = useState(30);
  const [kind, setKind] = useState<Kind>("releases");
  const [data, setData] = useState<{ key: string; tracks?: Track[]; releases?: Folder[] } | null>(null);
  const key = `${scope}-${days}-${kind}`;
  useEffect(() => {
    let alive = true;
    const p = kind === "tracks" ? api.topTracks(scope, days).then((tracks) => ({ key, tracks })) : api.topReleases(scope, days).then((releases) => ({ key, releases }));
    p.then((d) => alive && setData(d), () => alive && setData({ key, tracks: [], releases: [] }));
    return () => {
      alive = false;
    };
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps
  // plays: most played first
  const options: SortOption[] = [["plays", "plays"], AZ, DATE];
  const [sort, setSort] = useListSort("top", options);
  const sw = { value: sort, options, onChange: setSort };
  const tracks = useMemo(() => fixed(sortTracks(data?.tracks ?? [], sort)), [data, sort]);
  const releases = useMemo(() => fixed(sortFolders(data?.releases ?? [], sort)), [data, sort]);
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-4 pb-2">
        <Pills<Scope> value={scope} onChange={setScope} options={[["me", "me"], ["all", "all"]]} />
        <Pills<number> value={days} onChange={setDays} options={[[7, "7d"], [30, "30d"], [365, "1y"], [0, "all time"]]} />
        <Pills<Kind> value={kind} onChange={setKind} options={[["releases", "releases"], ["tracks", "tracks"]]} />
      </div>
      {!data || data.key !== key ? (
        <div className="flex justify-center py-16"><Spinner /></div>
      ) : kind === "tracks" ? (
        <TrackList key={key + sort} listKey={`history-top:${sort}:${key}`} fetcher={tracks} empty="nothing played in this period" sort={sw} />
      ) : (
        <FolderList key={key + sort} listKey={`history-top:${sort}:${key}`} fetcher={releases} empty="nothing played in this period" showPath sort={sw} />
      )}
    </>
  );
}

export function HistoryView() {
  const initial = new URLSearchParams(useSearch()).get("tab") === "top" ? "top" : "recent";
  const [tab, setTab] = useState<Tab>(initial);
  useEffect(() => setTab(initial), [initial]);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle>history</PageTitle>
      <Tabs<Tab> value={tab} onChange={setTab} tabs={[["recent", "recently played"], ["top", "most played"]]} />
      {tab === "recent" ? <Recent /> : <Top />}
    </div>
  );
}
