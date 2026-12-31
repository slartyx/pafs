import { ArrowDown, ArrowUp, Ban, Check, ChevronRight, Download, FolderOpen, KeyRound, LogOut, Plus, RefreshCw, Save, Search, Shield, Square, Trash2, UserPlus, X } from "lucide-react";
import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, LIBRARIES_CHANGED, api } from "../api/client";
import type { AdminLibrary, LibraryKind, PathCheck, ScanMode, ScanStatus, User } from "../api/types";
import { IconButton, Spinner } from "../components/ui";
import { ago, date, number, time } from "../lib/format";
import { useAppStore } from "../stores/app";
import { THEMES } from "../lib/themes";
import { PlaybackSection } from "./PlaybackSection";
import { AiSection } from "./AiSection";
import { ServerSection } from "./ServerSection";
import { SystemSection } from "./SystemSection";
import { PageTitle } from "./views";

const input = "h-10 w-full rounded-md border border-line bg-bg px-3 text-sm outline-none focus:border-accent";
const button = "inline-flex h-10 items-center justify-center gap-2 rounded-md bg-accent px-4 text-sm font-medium text-accent-fg hover:brightness-110 disabled:opacity-50";

const openKey = (id: string) => `pafs.settings.${id}`;

function readOpen(id: string, def: boolean): boolean {
  try {
    const v = localStorage.getItem(openKey(id));
    return v === null ? def : v === "1";
  } catch {
    return def;
  }
}

/** A block of the settings that folds: the title row stays, the state is remembered per block. */
function Section({ id, title, summary, defaultOpen = false, children }: { id: string; title: string; summary?: ReactNode; defaultOpen?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(() => readOpen(id, defaultOpen));
  const toggle = () => {
    const next = !open;
    setOpen(next);
    try {
      localStorage.setItem(openKey(id), next ? "1" : "0");
    } catch {
      /* blocked */
    }
  };
  return (
    <section className="rounded-xl border border-line bg-panel">
      <button type="button" onClick={toggle} aria-expanded={open} className="flex w-full items-center gap-2 rounded-xl px-4 py-3 text-left hover:bg-elev/50">
        <ChevronRight size={16} className={`shrink-0 text-muted transition-transform ${open ? "rotate-90" : ""}`} />
        <h2 className="text-sm font-semibold">{title}</h2>
        {summary && <span className="ml-auto min-w-0 truncate text-xs text-muted">{summary}</span>}
      </button>
      {open && <div className="border-t border-line p-4">{children}</div>}
    </section>
  );
}

export function SettingsView() {
  const user = useAppStore((s) => s.user);
  const theme = useAppStore((s) => s.theme);
  const [pwChanges, setPwChanges] = useState(0); // a new password removes the app password: load it again
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <PageTitle sub={user ? `${user.username}${user.isAdmin ? " · admin" : ""}` : undefined}>settings</PageTitle>
      <div className="mx-auto grid w-full max-w-3xl gap-3 px-4 pb-8">
        <Section id="appearance" title="appearance" summary={theme}>
          <ThemePicker />
        </Section>
        <Section id="playback" title="playback">
          <PlaybackSection />
        </Section>
        {user?.isAdmin && <LibrariesSection />}
        {user?.isAdmin && <ScanSection />}
        {user?.isAdmin && (
          <Section id="ai" title="ai search">
            <AiSection />
          </Section>
        )}
        {user?.isAdmin && (
          <Section id="server" title="server">
            <ServerSection />
          </Section>
        )}
        {user?.isAdmin && user.authMode !== "none" && <UsersSection me={user} />}
        {user && user.authMode !== "none" && <PasswordSection onChanged={() => setPwChanges((n) => n + 1)} />}
        {user && <SubsonicSection key={pwChanges} username={user.username} />}
        <Section id="system" title="system & statistics">
          <SystemSection />
        </Section>
        {user && user.authMode !== "none" && (
          <button
            type="button"
            onClick={async () => {
              await api.logout().catch(() => {});
              useAppStore.getState().setUser(null);
            }}
            className="inline-flex items-center gap-2 justify-self-start rounded-md border border-line px-3 py-2 text-sm hover:bg-elev"
          >
            <LogOut size={16} /> logout
          </button>
        )}
      </div>
    </div>
  );
}

/** The five presets with a small preview of each. Saved with the user and in this browser. */
function ThemePicker() {
  const theme = useAppStore((s) => s.theme);
  const setTheme = useAppStore((s) => s.setTheme);
  return (
    <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3" role="radiogroup" aria-label="theme">
      {THEMES.map((t) => (
        <button
          key={t.name}
          type="button"
          role="radio"
          aria-checked={theme === t.name}
          onClick={() => setTheme(t.name)}
          className={`flex items-center gap-3 rounded-md border px-3 py-2 text-left font-mono text-xs hover:bg-elev ${
            theme === t.name ? "border-accent" : "border-line"
          }`}
        >
          <span className="flex h-7 w-12 shrink-0 overflow-hidden rounded border border-line" aria-hidden>
            <span className="flex flex-1 items-center justify-center text-[10px] font-semibold" style={{ background: t.bg, color: t.text }}>
              aa
            </span>
            <span className="w-3" style={{ background: t.panel }} />
            <span className="w-2" style={{ background: t.accent }} />
          </span>
          <span className="flex-1">{t.name}</span>
          {theme === t.name && <Check size={14} className="text-accent" />}
        </button>
      ))}
    </div>
  );
}

const ghost = "inline-flex h-10 items-center justify-center gap-2 rounded-md border border-line px-3 text-sm hover:bg-elev disabled:opacity-50";

// a library card started a scan: the scan section polls right away
const SCAN_STARTED = "pafs:scan-started";

const librariesChanged = () => window.dispatchEvent(new Event(LIBRARIES_CHANGED));

function LibrariesSection() {
  const [libs, setLibs] = useState<AdminLibrary[] | null>(null);
  const [adding, setAdding] = useState(false);
  const notify = useAppStore((s) => s.notify);
  const load = () => api.adminLibraries().then(setLibs, (e: Error) => (notify(e.message), setLibs([])));
  useEffect(() => {
    load();
  }, []);
  const changed = () => {
    load();
    librariesChanged();
  };
  const move = async (i: number, d: -1 | 1) => {
    if (!libs) return;
    const ids = libs.map((l) => l.id);
    [ids[i], ids[i + d]] = [ids[i + d], ids[i]];
    await api.orderLibraries(ids).catch((e: Error) => notify(e.message));
    changed();
  };
  const total = libs ? libs.reduce((n, l) => n + l.releases, 0) : 0;
  return (
    <Section id="libraries" title="libraries" defaultOpen summary={libs ? `${libs.length} · ${number(total)} releases` : undefined}>
      {libs === null ? (
        <Spinner />
      ) : (
        <div className="grid gap-3">
          {libs.length === 0 && <p className="text-sm text-muted">no libraries yet</p>}
          {libs.map((l, i) => (
            <LibraryCard
              key={l.id}
              lib={l}
              onChanged={changed}
              onUp={i > 0 ? () => move(i, -1) : undefined}
              onDown={i < libs.length - 1 ? () => move(i, 1) : undefined}
            />
          ))}
          {adding ? (
            <NewLibrary
              onDone={(created) => {
                setAdding(false);
                if (created) changed();
              }}
            />
          ) : (
            <button type="button" className={`${ghost} justify-self-start`} onClick={() => setAdding(true)}>
              <Plus size={15} /> add library
            </button>
          )}
        </div>
      )}
      <p className="mt-3 text-xs text-muted">
        several paths in one library are merged: the same subdir in two paths is one dir. new or changed
        paths are read by the next scan.
      </p>
    </Section>
  );
}

// RootsEditor: ordered list of folders with check / add / move / remove.
const withPending = (roots: string[], pending: string) => {
  const p = pending.trim();
  return p && !roots.some((r) => r.toLowerCase() === p.toLowerCase()) ? [...roots, p] : roots;
};

// A typed but not yet added path is held by the parent: saving takes it along.
function RootsEditor({ roots, onChange, path, setPath }: { roots: string[]; onChange: (r: string[]) => void; path: string; setPath: (p: string) => void }) {
  const [check, setCheck] = useState<PathCheck | null>(null);
  const [checking, setChecking] = useState(false);
  const notify = useAppStore((s) => s.notify);
  const runCheck = async () => {
    const p = path.trim();
    if (!p) return null;
    setChecking(true);
    try {
      const c = await api.checkPath(p);
      setCheck(c);
      return c;
    } catch (e) {
      notify((e as Error).message);
      return null;
    } finally {
      setChecking(false);
    }
  };
  const add = async () => {
    const c = check?.path === path.trim() ? check : await runCheck();
    if (!c?.ok) return;
    if (roots.some((r) => r.toLowerCase() === c.path.toLowerCase())) {
      notify("path already added");
      return;
    }
    onChange([...roots, c.path]);
    setPath("");
    setCheck(null);
  };
  const swap = (i: number, j: number) => {
    const r = [...roots];
    [r[i], r[j]] = [r[j], r[i]];
    onChange(r);
  };
  return (
    <div className="grid gap-2">
      {roots.length > 0 && (
        <ul className="divide-y divide-line rounded-md border border-line">
          {roots.map((r, i) => (
            <li key={r} className="flex items-center gap-1 py-1 pl-3 pr-1">
              <FolderOpen size={14} className="shrink-0 text-muted" />
              <span className="min-w-0 flex-1 break-all font-mono text-xs">{r}</span>
              <IconButton label="move up" onClick={() => swap(i, i - 1)} disabled={i === 0}>
                <ArrowUp size={15} />
              </IconButton>
              <IconButton label="move down" onClick={() => swap(i, i + 1)} disabled={i === roots.length - 1}>
                <ArrowDown size={15} />
              </IconButton>
              <IconButton label="remove path" onClick={() => onChange(roots.filter((_, k) => k !== i))}>
                <X size={15} />
              </IconButton>
            </li>
          ))}
        </ul>
      )}
      <div className="flex flex-wrap gap-2">
        <input
          className={`${input} min-w-0 flex-1 font-mono`}
          placeholder="\\server\share\music  or  /music/labels"
          value={path}
          onChange={(e) => {
            setPath(e.target.value);
            setCheck(null);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              add();
            }
          }}
          spellCheck={false}
          autoComplete="off"
        />
        <button type="button" className={ghost} disabled={!path.trim() || checking} onClick={runCheck}>
          {checking ? <Spinner /> : <Search size={15} />} check
        </button>
        <button type="button" className={ghost} disabled={!path.trim() || checking} onClick={add}>
          <Plus size={15} /> add path
        </button>
      </div>
      {check && (
        <div className={`rounded-md p-2 text-xs ${check.ok ? "bg-elev" : "border border-red-500/40 text-red-500"}`}>
          {check.ok ? (
            <>
              <div className="flex items-center gap-1 text-accent">
                <Check size={14} /> readable · {number(check.folders)} subdirs
              </div>
              {check.sample.length > 0 && (
                <div className="mt-1 truncate font-mono text-muted">
                  {check.sample.join(" · ")}
                  {check.folders > check.sample.length ? " …" : ""}
                </div>
              )}
            </>
          ) : (
            <>not readable: {check.error}</>
          )}
        </div>
      )}
    </div>
  );
}

type FolderMode = "none" | "labels" | "artists";
const modeOf = (l: AdminLibrary): FolderMode => (l.artistDirs ? "artists" : l.labelDirs ? "labels" : "none");

/** What the first folder level below the roots means. */
function FolderModeSelect({ value, onChange }: { value: FolderMode; onChange: (m: FolderMode) => void }) {
  return (
    <label className="grid gap-1 text-sm sm:flex sm:items-center sm:gap-2">
      <span className="text-muted">first dir level:</span>
      <select className={`h-9 rounded-md border border-line bg-bg px-2 text-sm outline-none focus:border-accent`} value={value} onChange={(e) => onChange(e.target.value as FolderMode)}>
        <option value="none">plain dirs (e.g. year/month)</option>
        <option value="labels">label dirs – Name_(CODE)/release</option>
        <option value="artists">artist dirs – artist/release</option>
      </select>
    </label>
  );
}

/** Music, or audiobooks with their own view and a listening position. */
function KindSelect({ value, onChange }: { value: LibraryKind; onChange: (k: LibraryKind) => void }) {
  return (
    <label className="grid gap-1 text-sm sm:flex sm:items-center sm:gap-2">
      <span className="text-muted">kind:</span>
      <select className="h-9 rounded-md border border-line bg-bg px-2 text-sm outline-none focus:border-accent" value={value} onChange={(e) => onChange(e.target.value as LibraryKind)}>
        <option value="music">music</option>
        <option value="audiobook">audiobooks – own view, resume, not in genres / artists / generator</option>
      </select>
    </label>
  );
}

function LibraryCard({ lib, onChanged, onUp, onDown }: { lib: AdminLibrary; onChanged: () => void; onUp?: () => void; onDown?: () => void }) {
  const [name, setName] = useState(lib.name);
  const [stored, setRoots] = useState(lib.roots);
  const [pending, setPending] = useState("");
  const roots = withPending(stored, pending);
  const [mode, setMode] = useState(modeOf(lib));
  const [kind, setKind] = useState(lib.kind);
  const [busy, setBusy] = useState(false);
  const notify = useAppStore((s) => s.notify);
  useEffect(() => {
    setName(lib.name);
    setRoots(lib.roots);
    setPending("");
    setMode(modeOf(lib));
    setKind(lib.kind);
  }, [lib]);
  const rootsChanged = roots.join("\n") !== lib.roots.join("\n");
  const dirty = name.trim() !== lib.name || rootsChanged || mode !== modeOf(lib) || kind !== lib.kind;
  const removed = lib.roots.filter((r) => !roots.includes(r));
  const save = async () => {
    if (roots.length === 0) return notify("at least one path is needed");
    if (removed.length && !confirm(`removed paths:\n${removed.join("\n")}\n\ntheir tracks leave the library now (files stay untouched). continue?`)) return;
    setBusy(true);
    try {
      await api.updateLibrary(lib.id, {
        name: name.trim() !== lib.name ? name.trim() : undefined,
        roots: rootsChanged ? roots : undefined,
        ...(mode !== modeOf(lib) ? { labelDirs: mode === "labels", artistDirs: mode === "artists" } : {}),
        kind: kind !== lib.kind ? kind : undefined,
      });
      const added = roots.some((r) => !lib.roots.includes(r));
      const artistsToggled = (mode === "artists") !== lib.artistDirs;
      notify(mode !== modeOf(lib) && !artistsToggled ? "saved – run a complete scan to read it" : added ? "saved – run a scan to read it" : artistsToggled ? "saved – artists reassigned" : "saved");
      onChanged();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const scan = async (mode: ScanMode) => {
    try {
      await api.startScan(mode, lib.id);
      window.dispatchEvent(new Event(SCAN_STARTED));
      notify(`${lib.name}: ${mode} scan started`);
    } catch (e) {
      notify((e as Error).message === "a scan is already running" ? "a scan is already running" : (e as Error).message);
    }
  };
  const remove = async () => {
    if (!confirm(`remove library ${lib.name} (${number(lib.tracks)} tracks)?\n\nfiles stay untouched; favorites from this library are lost.`)) return;
    try {
      await api.deleteLibrary(lib.id);
      notify("library removed");
      onChanged();
    } catch (e) {
      notify((e as Error).message);
    }
  };
  const [open, setOpen] = useState(false);
  const expanded = open || dirty; // unsaved changes stay in view
  const modeLabel = { none: "plain dirs", labels: "label dirs", artists: "artist dirs" }[modeOf(lib)];
  return (
    <div className="rounded-lg border border-line bg-bg">
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={expanded} className="flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left hover:bg-elev/50">
        <ChevronRight size={15} className={`shrink-0 text-muted transition-transform ${expanded ? "rotate-90" : ""}`} />
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{lib.name}</span>
        {dirty && <span className="rounded bg-accent/15 px-1.5 py-0.5 text-[10px] text-accent">unsaved</span>}
        <span className="hidden shrink-0 font-mono text-[11px] text-muted sm:inline">
          {lib.kind === "audiobook" ? "audiobooks · " : ""}
          {modeLabel} · {lib.roots.length} {lib.roots.length === 1 ? "path" : "paths"}
        </span>
        <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted">{number(lib.releases)}</span>
      </button>
      {expanded && (
        <div className="grid gap-3 border-t border-line p-3">
          <div className="flex items-center gap-1">
            <input className={`${input} h-9 flex-1 font-medium`} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} aria-label="name" />
            <IconButton label="move up" onClick={onUp} disabled={!onUp}>
              <ArrowUp size={16} />
            </IconButton>
            <IconButton label="move down" onClick={onDown} disabled={!onDown}>
              <ArrowDown size={16} />
            </IconButton>
            <IconButton label="remove library" onClick={remove}>
              <Trash2 size={16} />
            </IconButton>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex-1 font-mono text-xs text-muted">
              {number(lib.releases)} releases · {number(lib.tracks)} tracks · {number(lib.folders)} dirs
            </div>
            <button type="button" className={`h-8 ${ghost.replace("h-10", "")} text-xs`} disabled={dirty} onClick={() => scan("quick")} title={dirty ? "save first" : "new and removed releases; known releases are not opened"}>
              <RefreshCw size={13} /> quick scan
            </button>
            <button type="button" className={`h-8 ${ghost.replace("h-10", "")} text-xs`} disabled={dirty} onClick={() => scan("full")} title={dirty ? "save first" : "also checks the date of every known release"}>
              full scan
            </button>
            <button type="button" className={`h-8 ${ghost.replace("h-10", "")} text-xs`} disabled={dirty} onClick={() => scan("complete")} title={dirty ? "save first" : "every file of every release (also changed tags), slow"}>
              complete scan
            </button>
          </div>
          <RootsEditor roots={stored} onChange={setRoots} path={pending} setPath={setPending} />
          <FolderModeSelect value={mode} onChange={setMode} />
          <KindSelect value={kind} onChange={setKind} />
          {kind !== lib.kind && kind === "audiobook" && (
            <p className="text-xs text-muted">its releases lose their labels and leave genres, artists, generator, history and ai search. back to music: a complete scan reads the labels again.</p>
          )}
          {dirty && (
            <div className="flex flex-wrap gap-2">
              <button type="button" className={button} disabled={busy} onClick={save}>
                {busy ? <Spinner /> : <Save size={15} />} save
              </button>
              <button
                type="button"
                className={ghost}
                onClick={() => {
                  setName(lib.name);
                  setRoots(lib.roots);
                  setPending("");
                  setMode(modeOf(lib));
                  setKind(lib.kind);
                }}
              >
                discard
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function NewLibrary({ onDone }: { onDone: (created: boolean) => void }) {
  const [name, setName] = useState("");
  const [stored, setRoots] = useState<string[]>([]);
  const [pending, setPending] = useState("");
  const roots = withPending(stored, pending);
  const [mode, setMode] = useState<FolderMode>("none");
  const [kind, setKind] = useState<LibraryKind>("music");
  const [busy, setBusy] = useState(false);
  const notify = useAppStore((s) => s.notify);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    if (roots.length === 0) return notify("add at least one path");
    setBusy(true);
    try {
      await api.createLibrary({ name: name.trim(), roots, labelDirs: mode === "labels", artistDirs: mode === "artists", kind });
      notify(`${name.trim()} created – run a scan to read it`);
      onDone(true);
    } catch (err) {
      notify((err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <form onSubmit={create} className="grid gap-3 rounded-lg border border-accent/50 bg-bg p-3">
      <input className={input} placeholder="library name" value={name} onChange={(e) => setName(e.target.value)} maxLength={64} required autoFocus />
      <RootsEditor roots={stored} onChange={setRoots} path={pending} setPath={setPending} />
      <FolderModeSelect value={mode} onChange={setMode} />
      <KindSelect value={kind} onChange={setKind} />
      <div className="flex flex-wrap gap-2">
        <button type="submit" className={button} disabled={busy || !name.trim() || roots.length === 0}>
          {busy ? <Spinner /> : <Plus size={15} />} create
        </button>
        <button type="button" className={ghost} onClick={() => onDone(false)}>
          cancel
        </button>
      </div>
    </form>
  );
}

const STATUS: Record<string, string> = { done: "done", running: "running", failed: "failed", cancelled: "stopped", aborted: "interrupted" };

function ScanSection() {
  const [st, setSt] = useState<ScanStatus | null>(null);
  const notify = useAppStore((s) => s.notify);
  const running = st?.current.running ?? false;
  useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setTimeout>;
    const poll = () =>
      api.scanStatus().then(
        (s) => {
          if (!alive) return;
          setSt(s);
          timer = setTimeout(poll, s.current.running ? 1500 : 10000);
        },
        () => alive && (timer = setTimeout(poll, 10000)),
      );
    poll();
    const now = () => {
      clearTimeout(timer);
      poll();
    };
    window.addEventListener(SCAN_STARTED, now);
    return () => {
      alive = false;
      clearTimeout(timer);
      window.removeEventListener(SCAN_STARTED, now);
    };
  }, []);
  const start = async (mode: ScanMode) => {
    try {
      await api.startScan(mode);
      notify(`${mode} scan started`);
      setSt(await api.scanStatus());
    } catch (e) {
      notify((e as Error).message);
    }
  };
  const [stopping, setStopping] = useState(false);
  const cancel = async () => {
    if (!confirm("stop the running scan?\n\nwhat it read so far stays, nothing is deleted. a later scan continues from there.")) return;
    setStopping(true);
    try {
      await api.cancelScan();
      notify("stopping scan…");
      window.dispatchEvent(new Event(SCAN_STARTED)); // poll right away
    } catch (e) {
      const m = (e as Error).message;
      notify(m.startsWith("the scan is finishing") ? "the scan is finishing and cannot be stopped now" : m);
    } finally {
      setStopping(false);
    }
  };
  const c = st?.current;
  const spin = (mode: ScanMode) => (running && c?.mode === mode ? "animate-spin" : "");
  return (
    <Section id="scan" title="scan all libraries" defaultOpen>
      <div className="flex flex-wrap gap-2">
        <button type="button" className={button} disabled={running} onClick={() => start("quick")}>
          <RefreshCw size={15} className={spin("quick")} /> quick scan
        </button>
        <button type="button" className="inline-flex h-10 items-center gap-2 rounded-md border border-line px-4 text-sm hover:bg-elev disabled:opacity-50" disabled={running} onClick={() => start("full")}>
          <RefreshCw size={15} className={spin("full")} /> full scan
        </button>
        <button type="button" className="inline-flex h-10 items-center gap-2 rounded-md border border-line px-4 text-sm hover:bg-elev disabled:opacity-50" disabled={running} onClick={() => start("complete")}>
          <RefreshCw size={15} className={spin("complete")} /> complete scan
        </button>
      </div>
      <p className="mt-2 text-xs text-muted">
        quick: new and removed releases, and changed ones of the last 30 days. full: also checks the date of every known release. complete: compares every file (also changed tags), slow. single libraries: open a library above and use its buttons.
      </p>
      {c?.running && (
        <div className="mt-3 rounded-md bg-elev p-3 font-mono text-xs">
          <div className="flex items-start gap-2">
            <div className="min-w-0 flex-1">
              {c.mode}{c.libraries ? ` · ${c.libraries}` : " · all libraries"} · {c.phase}
            </div>
            <button
              type="button"
              disabled={stopping}
              onClick={cancel}
              className="inline-flex shrink-0 items-center gap-1 rounded-md border border-red-500/50 px-2 py-1 font-sans text-xs text-red-500 hover:bg-red-500/10 disabled:opacity-50"
            >
              {stopping ? <Spinner /> : <Square size={12} />} stop
            </button>
          </div>
          <div className="text-muted">
            {number(c.dirs)} dirs · {number(c.files)} files · +{number(c.added)} ~{number(c.updated)} −{number(c.removed)}
            {c.skipped ? ` · ${number(c.skipped)} known releases skipped` : ""} · errors {c.errors}
          </div>
          {c.current && <div className="truncate text-muted">{c.current}</div>}
        </div>
      )}
      {st && st.runs[0]?.status === "failed" && st.runs[0].message && (
        <p className="mt-3 rounded-md border border-red-500/40 p-2 text-xs text-red-500">{st.runs[0].message}</p>
      )}
      {st && st.problems.length > 0 && (
        <details className="mt-3 rounded-md bg-elev p-2 text-xs">
          <summary className="cursor-pointer">
            {st.problems.length >= 300 ? "300+" : st.problems.length} files or dirs the last scan could not read
          </summary>
          <ul className="mt-2 max-h-64 overflow-y-auto font-mono">
            {st.problems.map((p, i) => (
              <li key={i} className="border-t border-line py-1">
                <div className="break-all">{p.path}</div>
                <div className="text-muted">{p.message}</div>
              </li>
            ))}
          </ul>
        </details>
      )}
      {st && st.runs.length > 0 && (
        <table className="mt-3 w-full text-left text-xs">
          <thead className="text-muted">
            <tr>
              <th className="py-1 font-normal">start</th>
              <th className="font-normal">mode</th>
              <th className="font-normal">library</th>
              <th className="font-normal">status</th>
              <th className="text-right font-normal">files</th>
              <th className="text-right font-normal">+ / ~ / −</th>
            </tr>
          </thead>
          <tbody className="font-mono">
            {st.runs.slice(0, 6).map((r) => (
              <tr key={r.id} className="border-t border-line" title={r.message ?? ""}>
                <td className="py-1">{date(r.startedAt)} {time(new Date(r.startedAt))}</td>
                <td>{r.mode}</td>
                <td className="max-w-32 truncate font-sans" title={r.libraries ?? "all"}>{r.libraries ?? "all"}</td>
                <td className={r.status === "failed" ? "text-red-500" : r.status === "cancelled" ? "text-amber-500" : ""}>{STATUS[r.status] ?? r.status}</td>
                <td className="text-right">{number(r.files)}</td>
                <td className="text-right">
                  {r.added}/{r.updated}/{r.removed}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Section>
  );
}

function UsersSection({ me }: { me: User }) {
  const [users, setUsers] = useState<User[] | null>(null);
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  const [admin, setAdmin] = useState(false);
  const [pwFor, setPwFor] = useState<number | null>(null);
  const notify = useAppStore((s) => s.notify);
  const load = () => api.users().then(setUsers, () => setUsers([]));
  useEffect(() => {
    load();
  }, []);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await api.createUser(name, pw, admin);
      setName("");
      setPw("");
      setAdmin(false);
      notify("user created");
      load();
    } catch (err) {
      notify((err as Error).message);
    }
  };
  return (
    <Section id="users" title="users">
      {users === null ? (
        <Spinner />
      ) : (
        <ul className="mb-3 divide-y divide-line">
          {users.map((u) => (
            <li key={u.id} className="py-2 text-sm">
              <div className="flex items-center gap-2">
              <span className="flex-1">
                {u.username} {u.isAdmin && <span className="ml-1 rounded bg-elev px-1.5 py-0.5 text-[10px] text-accent">admin</span>}
                {!u.isAdmin && u.downloadBanUntil && new Date(u.downloadBanUntil) > new Date() && (
                  <span className="ml-1 text-[11px] text-muted">download ban until {new Date(u.downloadBanUntil).toLocaleString()}</span>
                )}
              </span>
              {!u.isAdmin && u.downloadBanUntil && new Date(u.downloadBanUntil) > new Date() && (
                <IconButton
                  label="lift download ban"
                  onClick={async () => {
                    await api.updateUser(u.id, { liftDownloadBan: true }).catch((e: Error) => notify(e.message));
                    load();
                  }}
                >
                  <Ban size={16} />
                </IconButton>
              )}
              {!u.isAdmin && (
                <IconButton
                  label={u.canDownload ? "forbid downloads" : "allow downloads"}
                  active={u.canDownload}
                  onClick={async () => {
                    await api.updateUser(u.id, { canDownload: !u.canDownload }).catch((e: Error) => notify(e.message));
                    load();
                  }}
                >
                  <Download size={16} />
                </IconButton>
              )}
              {u.id !== me.id && (
                <>
                  <IconButton label="set password" active={pwFor === u.id} onClick={() => setPwFor(pwFor === u.id ? null : u.id)}>
                    <KeyRound size={16} />
                  </IconButton>
                  <IconButton
                    label={u.isAdmin ? "revoke admin" : "make admin"}
                    active={u.isAdmin}
                    onClick={async () => {
                      await api.updateUser(u.id, { isAdmin: !u.isAdmin }).catch((e: Error) => notify(e.message));
                      load();
                    }}
                  >
                    <Shield size={16} />
                  </IconButton>
                  <IconButton
                    label="delete"
                    onClick={async () => {
                      if (!confirm(`delete user ${u.username}?`)) return;
                      await api.deleteUser(u.id).catch((e: Error) => notify(e.message));
                      load();
                    }}
                  >
                    <Trash2 size={16} />
                  </IconButton>
                </>
              )}
              </div>
              {pwFor === u.id && <SetPassword user={u} onDone={() => setPwFor(null)} />}
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={create} className="grid gap-2 sm:grid-cols-[1fr_1fr_auto_auto] sm:items-center">
        <input className={input} placeholder="username" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" required minLength={2} />
        <input className={input} placeholder="password (min. 8)" type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="new-password" required minLength={8} />
        <label className="inline-flex items-center gap-2 text-sm">
          <input type="checkbox" checked={admin} onChange={(e) => setAdmin(e.target.checked)} /> admin
        </label>
        <button className={button} type="submit">
          <UserPlus size={15} /> create
        </button>
      </form>
    </Section>
  );
}

/** Admin sets a new password for another user; sessions, app password and cast links end. */
function SetPassword({ user, onDone }: { user: User; onDone: () => void }) {
  const [pw, setPw] = useState("");
  const [pw2, setPw2] = useState("");
  const [busy, setBusy] = useState(false);
  const notify = useAppStore((s) => s.notify);
  return (
    <form
      className="mt-2 grid gap-2 rounded-md bg-elev p-2 sm:grid-cols-[1fr_1fr_auto_auto]"
      onSubmit={async (e) => {
        e.preventDefault();
        if (pw !== pw2) return notify("passwords do not match");
        setBusy(true);
        try {
          await api.updateUser(user.id, { password: pw });
          notify(`password of ${user.username} changed – sessions, app password and cast links ended`);
          onDone();
        } catch (err) {
          notify((err as Error).message);
        } finally {
          setBusy(false);
        }
      }}
    >
      <input className={input} type="password" placeholder={`new password for ${user.username}`} value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="new-password" required minLength={8} autoFocus />
      <input className={input} type="password" placeholder="repeat" value={pw2} onChange={(e) => setPw2(e.target.value)} autoComplete="new-password" required minLength={8} />
      <button className={button} type="submit" disabled={busy}>
        {busy ? <Spinner /> : <Save size={15} />} set
      </button>
      <button type="button" className={ghost} onClick={onDone}>
        cancel
      </button>
    </form>
  );
}

/** App password for Subsonic / OpenSubsonic apps (Symfonium, Tempus, …), chosen by the user. */
function SubsonicSection({ username }: { username: string }) {
  const [info, setInfo] = useState<{ enabled: boolean; createdAt: string | null; lastUsedAt: string | null } | null>(null);
  const [pw, setPw] = useState("");
  const [shown, setShown] = useState<string | null>(null); // the app password, only while shown
  const notify = useAppStore((s) => s.notify);
  const load = () => {
    setShown(null);
    return api.subsonicInfo().then(setInfo, () => setInfo(null));
  };
  const show = async () => {
    try {
      setShown((await api.subsonicPassword()).password);
    } catch (err) {
      notify(err instanceof ApiError ? err.message : "error");
    }
  };
  useEffect(() => {
    load();
  }, []);
  const save = async (e: FormEvent) => {
    e.preventDefault();
    if (info?.enabled && !confirm("replace the app password? apps with the old one stop working.")) return;
    try {
      await api.setSubsonicPassword(pw);
      setPw("");
      notify("app password saved");
      load();
    } catch (err) {
      notify(err instanceof ApiError ? err.message : "error");
    }
  };
  const revoke = async () => {
    if (!confirm("remove the app password? apps using it stop working.")) return;
    await api.deleteSubsonicPassword().catch(() => {});
    load();
  };
  const row = "grid grid-cols-[6rem_1fr] gap-2 font-mono text-xs";
  return (
    <Section id="subsonic" title="subsonic apps">
      <p className="mb-3 text-xs text-muted">
        android apps that speak subsonic / opensubsonic (symfonium, tempus, ultrasonic, dsub) log in with an app password of your
        choice – not your login password, which they could not use safely. browse by folders; the album views follow later.
      </p>
      <div className="mb-3 grid gap-1">
        <div className={row}>
          <span className="text-muted">server</span>
          <span className="select-all break-all">{window.location.origin}</span>
        </div>
        <div className={row}>
          <span className="text-muted">username</span>
          <span className="select-all">{username}</span>
        </div>
        <div className={row}>
          <span className="text-muted">password</span>
          <span>
            {info?.enabled
              ? `set ${ago(info.createdAt!)}${info.lastUsedAt ? ` · last used ${ago(info.lastUsedAt)}` : " · not used yet"}`
              : "none yet"}
            {info?.enabled && (
              <button type="button" className="ml-2 text-muted hover:text-accent" onClick={shown === null ? show : () => setShown(null)}>
                {shown === null ? "[show]" : "[hide]"}
              </button>
            )}
          </span>
        </div>
        {shown !== null && (
          <div className={row}>
            <span />
            <span className="select-all break-all text-fg">{shown}</span>
          </div>
        )}
      </div>
      <form className="grid gap-2 sm:grid-cols-[1fr_auto_auto]" onSubmit={save}>
        <input
          className={input}
          type="password"
          placeholder={info?.enabled ? "new app password (min. 8)" : "app password (min. 8)"}
          value={pw}
          onChange={(e) => setPw(e.target.value)}
          autoComplete="new-password"
          required
          minLength={8}
          maxLength={128}
        />
        <button className={button} type="submit">
          save
        </button>
        {info?.enabled && (
          <button type="button" className="inline-flex h-10 items-center justify-center rounded-md border border-line px-4 text-sm hover:bg-elev" onClick={revoke}>
            remove
          </button>
        )}
      </form>
    </Section>
  );
}

function PasswordSection({ onChanged }: { onChanged: () => void }) {
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const notify = useAppStore((s) => s.notify);
  return (
    <Section id="password" title="change password">
      <form
        className="grid gap-2 sm:grid-cols-[1fr_1fr_auto]"
        onSubmit={async (e) => {
          e.preventDefault();
          try {
            await api.changePassword(cur, next);
            setCur("");
            setNext("");
            notify("password changed – other sessions, app password and cast links ended");
            onChanged();
          } catch (err) {
            notify(err instanceof ApiError ? err.message : "error");
          }
        }}
      >
        <input className={input} type="password" placeholder="current password" value={cur} onChange={(e) => setCur(e.target.value)} autoComplete="current-password" required />
        <input className={input} type="password" placeholder="new password (min. 8)" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" required minLength={8} />
        <button className={button} type="submit">
          save
        </button>
      </form>
    </Section>
  );
}

export function LoginView() {
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <div className="flex min-h-full items-center justify-center p-4">
      <form
        className="w-full max-w-sm rounded-2xl border border-line bg-panel p-6"
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setErr(null);
          try {
            const u = await api.login(name, pw);
            useAppStore.getState().setUser(u);
          } catch (e) {
            setErr(e instanceof ApiError && e.status === 401 ? "wrong username or password" : (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="mb-6 flex items-center gap-3">
          <img src="/favicon.svg" alt="" className="size-10" />
          <div>
            <div className="text-lg font-semibold">plain.audio.fs</div>
            <div className="font-mono text-xs text-muted">v{__APP_VERSION__} · login</div>
          </div>
        </div>
        <div className="grid gap-3">
          <input className={input} placeholder="username" value={name} onChange={(e) => setName(e.target.value)} autoComplete="username" autoFocus required />
          <input className={input} type="password" placeholder="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" required />
          {err && <div className="text-sm text-red-500">{err}</div>}
          <button className={button} type="submit" disabled={busy}>
            {busy ? <Spinner /> : "login"}
          </button>
        </div>
      </form>
    </div>
  );
}
