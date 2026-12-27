import { BookOpen, Dices, Disc3, Heart, ListChecks, ListMusic, History, Library as LibraryIcon, Music, Shapes, Sparkles, Tag, TrendingUp, User as UserIcon } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link, useLocation, useSearch } from "wouter";
import { api, type ListSort } from "../api/client";
import type { Count, Entity, Library, SearchResult, Stats } from "../api/types";
import { GroupSound } from "../components/GroupSound";
import { EntityList, FolderList, TrackList, collect } from "../components/lists";
import { Empty, FavButton, Spinner } from "../components/ui";
import { ScanBadge } from "../components/ScanBadge";
import { LabelInfo, LabelLogo } from "../components/ReleaseInfo";
import { OnlineStack } from "../components/Online";
import { AiSearch, SearchModeSwitch } from "./AiViews";
import { bytes, duration, number } from "../lib/format";
import { AZ, DATE, useListSort, type SortOption } from "../lib/sort";
import { useAppStore } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";

export function Tabs<T extends string>({ value, onChange, tabs }: { value: T; onChange(v: T): void; tabs: [NoInfer<T>, ReactNode][] }) {
  // on a phone the chosen one may be out of sight
  const bar = useRef<HTMLDivElement>(null);
  useEffect(() => {
    void bar.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" }); // a promise in newer browsers: not to be returned
  }, [value]);
  return (
    <div ref={bar} className="flex shrink-0 gap-1 overflow-x-auto px-4 pb-2" role="tablist">
      {tabs.map(([k, label]) => (
        <button
          key={k}
          role="tab"
          aria-selected={value === k}
          type="button"
          onClick={() => onChange(k)}
          className={`shrink-0 whitespace-nowrap rounded-full px-3.5 py-1.5 text-sm ${value === k ? "bg-fg text-bg" : "bg-elev text-muted hover:text-fg"}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

export function PageTitle({ children, sub, actions }: { children: ReactNode; sub?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex shrink-0 items-center gap-2 px-4 pb-1.5 pt-2 md:pb-2 md:pt-3">
      <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2.5 gap-y-0.5 md:block">
        <h1 className="truncate text-base font-semibold md:text-xl">{children}</h1>
        {sub && <div className="min-w-0 text-[11px] text-muted md:text-xs">{sub}</div>}
      </div>
      {actions}
    </div>
  );
}

// ---------- Home: libraries + recently added ----------

export function HomeView() {
  const [libs, setLibs] = useState<Library[] | null>(null);
  const [stats, setStats] = useState<Stats | null>(null);
  useEffect(() => {
    api.libraries().then(setLibs, () => setLibs([]));
    api.stats().then(setStats, () => {});
  }, []);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle
        sub={stats && `${number(stats.releases)} releases · ${number(stats.tracks)} tracks · ${duration(stats.durationMs)} · ${bytes(stats.size)}`}
      >
        libraries
      </PageTitle>
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-4 pb-2 lg:hidden">
        <OnlineStack />
        <ScanBadge />
      </div>
      {/* many libraries scroll here: taller than the screen they would push the page itself into scrolling
          (and the player bar and bottom nav with it) */}
      <div className="grid max-h-[45dvh] shrink-0 gap-2 overflow-y-auto px-4 pb-3 sm:grid-cols-2 xl:grid-cols-3">
        {libs === null && <Spinner />}
        {libs?.length === 0 && <Empty>no libraries yet – add one in settings</Empty>}
        {libs?.map((l) =>
          l.rootFolderId ? (
            <Link
              key={l.id}
              href={`/f/${l.rootFolderId}`}
              className="flex items-center gap-3 rounded-xl border border-line bg-panel px-4 py-3 hover:border-accent/60"
            >
              <LibraryIcon size={22} className="shrink-0 text-accent" />
              <div className="min-w-0 flex-1">
                <div className="truncate font-mono font-semibold">{l.name}</div>
                <div className="text-xs text-muted">
                  {number(l.children)} dirs · {number(l.releases)} {l.kind === "audiobook" ? "audiobooks" : "releases"}
                  {l.labelDirs ? " · label dirs" : ""}
                </div>
              </div>
            </Link>
          ) : (
            <div key={l.id} className="rounded-xl border border-dashed border-line px-4 py-3 text-sm text-muted">
              {l.name}: not scanned yet
            </div>
          ),
        )}
      </div>
      <div className="flex shrink-0 items-center justify-between px-4 pt-2">
        <h2 className="text-sm font-semibold">recently added</h2>
        <Link href="/releases?sort=recent" className="text-xs text-muted hover:text-accent">
          all releases
        </Link>
      </div>
      <FolderList listKey="home-recent" fetcher={api.releases("added", 100)} empty="no releases yet" showPath />
    </div>
  );
}

// ---------- Releases ----------

export function ReleasesView() {
  const search = useSearch();
  const [, navigate] = useLocation();
  // date: newest dir first; added: newest in the index first ("recently added")
  const p = new URLSearchParams(search).get("sort");
  const sort = p === "date" ? "date" : p === "recent" || p === "added" ? "added" : "name";
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle>releases</PageTitle>
      <Tabs value={sort} onChange={(s) => navigate(`/releases?sort=${s}`, { replace: true })} tabs={[["name", "a–z"], ["date", "date"], ["added", "added"]]} />
      <FolderList key={sort} listKey={`releases:${sort}`} fetcher={api.releases(sort)} empty="no releases" showPath />
    </div>
  );
}

// ---------- Artists / Labels ----------

export function EntitiesView({ kind }: { kind: "artists" | "labels" }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle>{kind === "artists" ? "artists" : "labels"}</PageTitle>
      <EntityList kind={kind} />
    </div>
  );
}

export function EntityView({ kind, id }: { kind: "artists" | "labels"; id: number }) {
  const [e, setE] = useState<Entity | null>(null);
  useEffect(() => {
    setE(null);
    (kind === "artists" ? api.artist(id) : api.label(id)).then(setE, () => {});
  }, [kind, id]);
  const [sort, setSort] = useListSort("releases", [AZ, DATE]);
  const fetcher = useMemo(() => (kind === "artists" ? api.artistReleases(id, sort) : api.labelReleases(id, sort)), [kind, id, sort]);
  const Icon = kind === "artists" ? UserIcon : Tag;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle
        sub={e ? `${number(e.releases)} releases${e.code ? ` · code ${e.code}` : ""}` : " "}
        actions={kind === "artists" && <FavButton kind="artists" id={id} />}
      >
        <span className="inline-flex items-center gap-2">
          {kind === "labels" && <LabelLogo src={`${api.labelLogoUrl(id)}?s=thumb`} size={40} className="mr-1" />}
          <Icon size={18} className="text-accent" /> {e?.name ?? "…"}
        </span>
      </PageTitle>
      {kind === "labels" && <LabelInfo labelId={id} className="shrink-0 px-4 pb-2" />}
      <GroupSound kind={kind} id={id} />
      <FolderList
        key={`${kind}${id}${sort}`}
        listKey={`${kind}:${id}:${sort}`}
        fetcher={fetcher}
        empty="no releases"
        showPath
        contextLabel={kind === "labels" ? e?.name : null}
        sort={{ value: sort, options: [AZ, DATE], onChange: (v) => setSort(v as ListSort) }}
        playAll={async () => api.generatorTracks((await collect(fetcher, MAX_PLAY_RELEASES)).map((f) => f.id))}
      />
    </div>
  );
}

// ---------- Library hub (phone) ----------

export function LibraryHub() {
  const ai = useAppStore((s) => !!s.ai?.enabled);
  const books = useAudiobooks((s) => s.ids.size > 0);
  const items: [string, string, typeof Disc3][] = [
    ["/releases", "releases", Disc3],
    ["/releases?sort=added", "recently added", Music],
    ["/artists", "artists", UserIcon],
    ["/labels", "labels", Tag],
    ["/genres", "genres", Shapes],
    ...(books ? [["/audiobooks", "audiobooks", BookOpen] as [string, string, typeof Disc3]] : []),
    ["/playlists", "playlists", ListMusic],
    ["/generator", "generator", Dices],
    ["/wanted", "wanted", ListChecks],
    ["/favorites", "favorites", Heart],
    ["/history", "recently played", History],
    ["/history?tab=top", "most played", TrendingUp],
    ...(ai ? [["/ai", "ai atlas", Sparkles] as [string, string, typeof Disc3]] : []),
  ];
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <PageTitle>library</PageTitle>
      <div className="flex flex-col px-2">
        {items.map(([href, label, Icon]) => (
          <Link key={href} href={href} className="flex h-14 items-center gap-4 rounded-lg px-3 text-base hover:bg-elev">
            <Icon size={20} className="text-accent" /> {label}
          </Link>
        ))}
      </div>
    </div>
  );
}

// ---------- Favorites ----------

export function FavoritesView() {
  const [tab, setTab] = useState<"folders" | "tracks" | "artists">("folders");
  // fav: last favorited first
  const options: SortOption<"fav" | ListSort>[] = [["fav", "faved"], AZ, DATE];
  const [sort, setSort] = useListSort("favorites", options);
  const sw = { value: sort, options, onChange: (v: string) => setSort(v as "fav" | ListSort) };
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle>favorites</PageTitle>
      <Tabs<"folders" | "tracks" | "artists">
        value={tab}
        onChange={setTab}
        tabs={[["folders", "releases & dirs"], ["tracks", "tracks"], ["artists", "artists"]]}
      />
      {tab === "folders" ? (
        <FolderList key={sort} listKey={`fav-folders:${sort}`} fetcher={api.favoriteFolders(sort)} empty="no favorite dirs yet (♥ on a release)" showPath sort={sw} />
      ) : tab === "tracks" ? (
        <TrackList key={sort} listKey={`fav-tracks:${sort}`} fetcher={api.favoriteTracks(sort)} empty="no favorite tracks yet" sort={sw} />
      ) : (
        <EntityList key={sort} kind="artists" favorites={{ fetcher: api.favoriteArtists(sort), sort: sw }} />
      )}
    </div>
  );
}

// ---------- Search ----------

export function SearchView() {
  const params = new URLSearchParams(useSearch());
  const q = (params.get("q") ?? "").trim();
  const ai = params.get("mode") === "ai";
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <SearchModeSwitch q={q} mode={ai ? "ai" : "text"} />
      {ai ? <AiSearch q={q} /> : <TextSearch q={q} />}
    </div>
  );
}

function TextSearch({ q }: { q: string }) {
  const [res, setRes] = useState<SearchResult | null>(null);
  const [tab, setTab] = useState<"releases" | "tracks">("releases");
  const [sort, setSort] = useListSort("search", [AZ, DATE]);
  const sw = { value: sort, options: [AZ, DATE], onChange: (v: string) => setSort(v as ListSort) };
  useEffect(() => {
    if (!q) {
      setRes(null);
      return;
    }
    const ctl = new AbortController();
    api.search(q, ctl.signal).then(
      (r) => {
        setRes(r);
        if (r.releases.items.length === 0 && r.tracks.items.length > 0) setTab("tracks");
        else setTab("releases");
      },
      () => {},
    );
    return () => ctl.abort();
  }, [q]);

  if (!q) return <Empty>search dirs, artists, titles, labels and file names</Empty>;
  if (!res || res.query !== q) return <div className="flex justify-center py-16"><Spinner /></div>;
  const fmt = (n?: number) => (n === undefined ? "" : n >= 10000 ? "10,000+" : number(n));
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {(res.artists.length > 0 || res.labels.length > 0) && (
        <div className="flex shrink-0 gap-2 overflow-x-auto px-4 pb-2 pt-3 [scrollbar-width:none]">
          {res.labels.map((l) => (
            <Chip key={`l${l.id}`} href={`/labels/${l.id}`} icon={<Tag size={13} />} label={l.name} count={l.releases} />
          ))}
          {res.artists.map((a) => (
            <Chip key={`a${a.id}`} href={`/artists/${a.id}`} icon={<UserIcon size={13} />} label={a.name} count={a.releases} />
          ))}
        </div>
      )}
      <div className="pt-2">
        <Tabs<"releases" | "tracks">
          value={tab}
          onChange={setTab}
          tabs={[
            ["releases", `dirs ${fmt(res.releases.total)}`],
            ["tracks", `tracks ${fmt(res.tracks.total)}`],
          ]}
        />
      </div>
      {tab === "releases" ? (
        <FolderList
          key={`r${q}${sort}`}
          listKey={`search-r:${sort}:${q}`}
          fetcher={api.searchReleases(q, sort)}
          empty="no results"
          showPath
          sort={sw}
          playAll={async () => api.generatorTracks((await collect(api.searchReleases(q, sort), MAX_PLAY_RELEASES)).map((f) => f.id))}
        />
      ) : (
        <TrackList
          key={`t${q}${sort}`}
          listKey={`search-t:${sort}:${q}`}
          fetcher={api.searchTracks(q, sort)}
          empty="no results (words need 3+ characters)"
          sort={sw}
          playAll={() => collect(api.searchTracks(q, sort), MAX_PLAY_TRACKS)}
        />
      )}
    </div>
  );
}

// play all of a search result: the first releases / tracks in the list's order (the generator's limit)
const MAX_PLAY_RELEASES = 300;
const MAX_PLAY_TRACKS = 2000;

function Chip({ href, icon, label, count }: { href: string; icon: ReactNode; label: string; count: number }) {
  return (
    <Link href={href} className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-line bg-panel px-3 py-1.5 text-sm hover:border-accent/60">
      <span className="text-accent">{icon}</span>
      {label}
      <span className="font-mono text-[11px] text-muted">{count}</span>
    </Link>
  );
}

// ---------- Genres ----------

export function GenresView() {
  const [list, setList] = useState<Count[] | null>(null);
  useEffect(() => {
    api.genres().then(setList, () => setList([]));
  }, []);
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <PageTitle sub={list ? `${number(list.length)} genres` : " "}>genres</PageTitle>
      {list === null && <div className="flex justify-center py-10"><Spinner /></div>}
      {list?.length === 0 && <Empty>no genres yet – they come from tags and zipscript dirs</Empty>}
      <div className="flex flex-col px-2 pb-6">
        {list?.map((g) => (
          <Link
            key={g.name}
            href={`/genres/${encodeURIComponent(g.name)}`}
            className="flex h-12 items-center gap-3 rounded-lg px-3 text-[15px] hover:bg-elev active:bg-elev"
          >
            <Shapes size={17} className="shrink-0 text-accent" />
            <span className="min-w-0 flex-1 truncate">{g.name}</span>
            <span className="font-mono text-xs tabular-nums text-muted">{number(g.count)}</span>
          </Link>
        ))}
      </div>
    </div>
  );
}

export function GenreView({ name }: { name: string }) {
  const [sort, setSort] = useListSort("releases", [AZ, DATE]);
  const fetcher = useMemo(() => api.genreReleases(name, sort), [name, sort]);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle>
        <span className="inline-flex items-center gap-2">
          <Shapes size={18} className="text-accent" /> {name}
        </span>
      </PageTitle>
      <FolderList
        key={name + sort}
        listKey={`genre:${sort}:${name}`}
        fetcher={fetcher}
        empty="no releases"
        showPath
        sort={{ value: sort, options: [AZ, DATE], onChange: (v) => setSort(v as ListSort) }}
      />
    </div>
  );
}