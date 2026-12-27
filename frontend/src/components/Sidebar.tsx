import { BookOpen, ChevronRight, Dices, Disc3, Filter, ListChecks, ListMusic, FolderTree, Heart, History, Home, Library as LibraryIcon, MessageCircle, Settings, Shapes, Sparkles, Tag, User, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useLocation, useRoute } from "wouter";
import { LIBRARIES_CHANGED, api } from "../api/client";
import type { Folder, Library } from "../api/types";
import { useAppStore, type SidebarTab } from "../stores/app";
import { useAudiobooks } from "../stores/audiobooks";
import { EntityList } from "./lists";
import { Spinner } from "./ui";
import { UnreadBadge } from "./Online";
import { useUnread } from "../stores/chat";
import { useWantedNew } from "../stores/wanted";
import { VirtualList } from "./VirtualList";

interface Node {
  id: number;
  name: string;
  depth: number;
  hasKids: boolean;
  more?: boolean; // "show all" link when a folder has more than one page of subfolders
  parent?: number;
}

// Loaded subfolder lists outlive the panel, so switching the sidebar tab back and forth does not
// reload the tree. Cleared when libraries change.
let libsCache: Library[] | null = null;
const kidsCache = new Map<number, Node[]>();

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** One row of the folder tree (also used by the filtered tree). */
function TreeRow({ n, active, expander, muted = false }: { n: Node; active: boolean; expander: ReactNode; muted?: boolean }) {
  const [, navigate] = useLocation();
  return (
    <div
      className={`mx-1 flex h-full items-center gap-1 rounded-md pr-2 text-[13px] ${active ? "bg-sel text-accent" : "hover:bg-elev"}`}
      style={{ paddingLeft: 4 + n.depth * 14 }}
    >
      {expander}
      <button
        type="button"
        onClick={() => navigate(`/f/${n.more ? n.parent : n.id}`)}
        className={`min-w-0 flex-1 truncate text-left ${n.depth === 0 ? "font-semibold" : "font-mono"} ${n.more || muted ? "text-muted" : ""}`}
        title={n.name}
      >
        {n.depth === 0 && <LibraryIcon size={13} className="mr-1.5 inline text-accent" />}
        {n.name}
      </button>
    </div>
  );
}

const noExpander = <span className="size-6 shrink-0" />;

/**
 * Lazy folder tree of every library. Only grouping folders (labels, years, months) are in the
 * tree; releases open in the main view. Flattened and virtualized, so thousands of label
 * folders stay smooth. Everything starts collapsed; what is expanded is remembered.
 */
function FolderTreePanel() {
  const [libs, setLibs] = useState<Library[] | null>(libsCache);
  const [kids, setKids] = useState<Map<number, Node[] | "loading">>(() => new Map(kidsCache));
  const open = useAppStore((s) => s.treeOpen);
  const toggle = useAppStore((s) => s.toggleTreeFolder);
  const [, params] = useRoute("/f/:id");
  const activeId = params ? Number(params.id) : -1;

  useEffect(() => {
    const load = (changed: boolean) =>
      api.libraries().then((l) => {
        if (changed) {
          kidsCache.clear();
          setKids(new Map());
        }
        libsCache = l;
        setLibs(l);
      }, () => setLibs([]));
    load(false);
    const onChange = () => load(true);
    window.addEventListener(LIBRARIES_CHANGED, onChange);
    return () => window.removeEventListener(LIBRARIES_CHANGED, onChange);
  }, []);

  const load = useCallback((id: number) => {
    setKids((m) => new Map(m).set(id, "loading"));
    api.folderDirs(id).then(
      (p) => {
        const nodes: Node[] = p.items.map((f) => ({ id: f.id, name: f.name, depth: 0, hasKids: f.dirs > 0 }));
        if (p.next) nodes.push({ id: -id, name: "… show all", depth: 0, hasKids: false, more: true, parent: id });
        kidsCache.set(id, nodes);
        setKids((m) => new Map(m).set(id, nodes));
      },
      () => setKids((m) => new Map(m).set(id, [])),
    );
  }, []);

  // flattened visible rows, plus the expanded folders whose subfolders are not loaded yet
  const [flat, need] = useMemo(() => {
    const out: Node[] = [];
    const missing: number[] = [];
    const walk = (id: number, depth: number) => {
      const k = kids.get(id);
      if (!k) missing.push(id);
      if (!k || k === "loading") return;
      for (const n of k) {
        out.push({ ...n, depth });
        if (open.has(n.id) && n.hasKids) walk(n.id, depth + 1);
      }
    };
    for (const l of libs ?? []) {
      if (!l.rootFolderId) continue;
      out.push({ id: l.rootFolderId, name: l.name, depth: 0, hasKids: l.dirs > 0 });
      if (open.has(l.rootFolderId) && l.dirs > 0) walk(l.rootFolderId, 1);
    }
    return [out, missing];
  }, [libs, kids, open]);

  useEffect(() => {
    for (const id of need) load(id);
  }, [need, load]);

  if (!libs) return <div className="p-4"><Spinner /></div>;
  return (
    <VirtualList
      className="min-h-0 flex-1"
      count={flat.length}
      rowHeight={30}
      getKey={(i) => flat[i].id}
      renderRow={(i) => {
        const n = flat[i];
        const loaded = kids.get(n.id);
        const loading = loaded === "loading";
        // a label or month folder holds only releases: nothing to expand in the tree
        const expandable = n.hasKids && !(Array.isArray(loaded) && loaded.length === 0);
        const isOpen = open.has(n.id) && expandable;
        return (
          <TreeRow
            n={n}
            active={n.id === activeId}
            expander={
              expandable ? (
                <button type="button" aria-label={isOpen ? "collapse" : "expand"} onClick={() => toggle(n.id)} className="flex size-6 shrink-0 items-center justify-center rounded text-muted hover:text-fg">
                  {loading ? <Spinner className="size-3" /> : <ChevronRight size={14} className={`transition-transform ${isOpen ? "rotate-90" : ""}`} />}
                </button>
              ) : noExpander
            }
          />
        );
      }}
    />
  );
}

/** The folder tree reduced to folders whose name contains the filter, shown in place with their parents. */
type FilteredTree = { q: string; rows: (Node & { match: boolean })[]; more: boolean };
let lastFiltered: FilteredTree | null = null; // shown at once when switching back to the dirs tab

function FilteredTreePanel({ q }: { q: string }) {
  const [res, setRes] = useState<FilteredTree | null>(lastFiltered?.q === q ? lastFiltered : null);
  const [error, setError] = useState(false);
  const [, params] = useRoute("/f/:id");
  const activeId = params ? Number(params.id) : -1;

  useEffect(() => {
    const ctl = new AbortController();
    setError(false);
    api.folderTree(q, ctl.signal).then(
      (t) => {
        const matches = new Set(t.matches);
        const byParent = new Map<number | null, Folder[]>();
        for (const f of t.items) byParent.set(f.parentId, [...(byParent.get(f.parentId) ?? []), f]);
        const rows: (Node & { match: boolean })[] = [];
        const walk = (id: number, depth: number) => {
          for (const f of byParent.get(id) ?? []) {
            rows.push({ id: f.id, name: f.name, depth, hasKids: false, match: matches.has(f.id) });
            walk(f.id, depth + 1);
          }
        };
        // library roots in sidebar order (the root folder carries the library name)
        const roots = (byParent.get(null) ?? []).slice();
        const order = new Map((libsCache ?? []).map((l, i) => [l.rootFolderId, i]));
        roots.sort((a, b) => (order.get(a.id) ?? 1e9) - (order.get(b.id) ?? 1e9));
        for (const r of roots) {
          rows.push({ id: r.id, name: r.name, depth: 0, hasKids: false, match: false });
          walk(r.id, 1);
        }
        lastFiltered = { q, rows, more: t.more };
        setRes(lastFiltered);
      },
      () => !ctl.signal.aborted && setError(true),
    );
    return () => ctl.abort();
  }, [q]);

  if (error) return <div className="px-4 py-2 text-xs text-muted">filter failed</div>;
  if (!res) return <div className="p-4"><Spinner /></div>;
  if (!res.rows.length) return <div className="px-4 py-2 text-xs text-muted">no matching dirs</div>;
  const rows = res.rows;
  return (
    <>
      {res.more && <div className="px-4 pb-1 text-[11px] text-muted">first 500 matches – type more to narrow</div>}
      <VirtualList
        className="min-h-0 flex-1"
        count={rows.length}
        rowHeight={30}
        getKey={(i) => rows[i].id}
        renderRow={(i) => <TreeRow n={rows[i]} active={rows[i].id === activeId} expander={noExpander} muted={!rows[i].match && rows[i].depth > 0} />}
      />
    </>
  );
}

/** Small filter line under the dirs | artists | labels switch. Esc clears it. */
function QuickFilter({ tab }: { tab: SidebarTab }) {
  const value = useAppStore((s) => s.sidebarFilter[tab]);
  const set = useAppStore((s) => s.setSidebarFilter);
  const what = tab === "tree" ? "dirs" : tab;
  return (
    <div className="relative mx-3 mt-2">
      <Filter size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted" />
      <input
        type="text"
        value={value}
        onChange={(e) => set(tab, e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            set(tab, "");
            e.currentTarget.blur();
          }
          e.stopPropagation(); // keep the list shortcuts (space, a, f, /) out of the input
        }}
        placeholder={`filter ${what}…`}
        aria-label={`filter ${what}`}
        spellCheck={false}
        autoComplete="off"
        className="h-7 w-full rounded-md border border-line bg-elev pl-7 pr-7 text-xs outline-none placeholder:text-muted focus:border-accent"
      />
      {value && (
        <button type="button" aria-label="clear filter" onClick={() => set(tab, "")} className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-muted hover:text-fg">
          <X size={12} />
        </button>
      )}
    </div>
  );
}

function TreeTab() {
  const q = useDebounced(useAppStore((s) => s.sidebarFilter.tree).trim(), 200);
  return q ? <FilteredTreePanel q={q} /> : <FolderTreePanel />;
}

function EntityTab({ kind, activeId }: { kind: "artists" | "labels"; activeId?: number }) {
  const q = useDebounced(useAppStore((s) => s.sidebarFilter[kind]).trim(), 200);
  return <EntityList kind={kind} q={q} dense activeId={activeId} />;
}

const NAV: [string, string, typeof Home][] = [
  ["/", "libraries", Home],
  ["/releases", "releases", Disc3],
  ["/genres", "genres", Shapes],
  ["/audiobooks", "audiobooks", BookOpen], // only with an audiobook library
  ["/playlists", "playlists", ListMusic],
  ["/generator", "generator", Dices],
  ["/wanted", "wanted", ListChecks],
  ["/favorites", "favorites", Heart],
  ["/history", "history", History],
  ["/ai", "ai atlas", Sparkles], // only with ai search
  ["/chat", "chat", MessageCircle],
  ["/settings", "settings", Settings],
];

export function Sidebar() {
  const tab = useAppStore((s) => s.sidebarTab);
  const setTab = useAppStore((s) => s.setSidebarTab);
  const [loc] = useLocation();
  const [, artist] = useRoute("/artists/:id");
  const [, label] = useRoute("/labels/:id");
  const unread = useUnread();
  const wantedNew = useWantedNew((s) => s.n);
  useEffect(() => {
    // found entries of the wanted list: on start and every 10 minutes
    useWantedNew.getState().refresh();
    const t = setInterval(() => useWantedNew.getState().refresh(), 10 * 60_000);
    return () => clearInterval(t);
  }, []);
  const ai = useAppStore((s) => !!s.ai?.enabled);
  const books = useAudiobooks((s) => s.ids.size > 0);
  const tabs: [SidebarTab, string, typeof Home][] = [
    ["tree", "dirs", FolderTree],
    ["artists", "artists", User],
    ["labels", "labels", Tag],
  ];
  return (
    <aside className="flex w-72 shrink-0 flex-col border-r border-line bg-panel">
      <div className="flex items-center gap-2 px-4 py-3">
        <img src="/favicon.svg" alt="" className="size-7" />
        <span className="text-lg font-semibold tracking-tight">plain.audio.fs</span>
        <span className="ml-auto font-mono text-[10px] text-muted" title="version">v{__APP_VERSION__}</span>
      </div>
      <nav className="flex flex-col px-2">
        {NAV.filter(([href]) => (href !== "/ai" || ai) && (href !== "/audiobooks" || books)).map(([href, label, Icon]) => {
          const active = href === "/" ? loc === "/" : loc.startsWith(href);
          return (
            <Link key={href} href={href} className={`flex h-9 items-center gap-3 rounded-md px-3 text-sm ${active ? "bg-elev text-fg" : "text-muted hover:text-fg"}`}>
              <Icon size={16} /> {label}
              {href === "/chat" && <UnreadBadge n={unread} className="ml-auto" />}
              {href === "/wanted" && <UnreadBadge n={wantedNew} className="ml-auto" />}
            </Link>
          );
        })}
      </nav>
      <div className="mx-3 mt-3 flex rounded-lg bg-elev p-0.5 text-xs" role="tablist">
        {tabs.map(([k, label, Icon]) => (
          <button
            key={k}
            type="button"
            role="tab"
            aria-selected={tab === k}
            onClick={() => setTab(k)}
            className={`flex flex-1 items-center justify-center gap-1.5 rounded-md py-1.5 ${tab === k ? "bg-panel text-fg shadow-sm" : "text-muted hover:text-fg"}`}
          >
            <Icon size={13} /> {label}
          </button>
        ))}
      </div>
      <QuickFilter key={tab} tab={tab} />
      <div className="mt-2 flex min-h-0 flex-1 flex-col">
        {tab === "tree" && <TreeTab />}
        {tab === "artists" && <EntityTab kind="artists" activeId={artist ? Number(artist.id) : undefined} />}
        {tab === "labels" && <EntityTab kind="labels" activeId={label ? Number(label.id) : undefined} />}
      </div>
    </aside>
  );
}
