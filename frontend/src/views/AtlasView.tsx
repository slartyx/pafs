import { ArrowLeftRight, RefreshCw, Shuffle } from "lucide-react";
import { useEffect, useState } from "react";
import { useLocation, useSearch } from "wouter";
import { api } from "../api/client";
import type { Atlas } from "../api/types";
import { hue, playClusterMix } from "../components/atlasLib";
import { SoundMap, type Lit } from "../components/SoundMap";
import { Empty, IconButton, Spinner } from "../components/ui";
import { number } from "../lib/format";
import { useAppStore } from "../stores/app";
import { DuplicatesTab, GenresTab, LabelsTab, ListeningTab, ReleaseLink, YearsTab } from "./AtlasTabs";
import { PageTitle, Tabs } from "./views";

/**
 * The ai atlas: the analysed releases as a sound map (alike sounds lie close), the sound clusters
 * CLAP names itself and bridges between genres; in tabs of their own genres, labels and artists,
 * the years, duplicates and what somebody listens to (AtlasTabs).
 */

function Tile({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-lg border border-line bg-panel px-3 py-2">
      <div className="text-xs text-muted">{label}</div>
      <div className="text-lg font-semibold tabular-nums">{value}</div>
      {sub && <div className="text-[11px] text-muted">{sub}</div>}
    </div>
  );
}

type Tab = "map" | "genres" | "labels" | "years" | "duplicates" | "listening";
const TABS: [Tab, string][] = [
  ["map", "map"],
  ["genres", "genres"],
  ["labels", "labels & artists"],
  ["years", "years"],
  ["duplicates", "duplicates"],
  ["listening", "listening"],
];

export function AtlasView() {
  const [a, setA] = useState<Atlas | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [focus, setFocus] = useState<number | null>(null);
  const admin = useAppStore((s) => !!s.user?.isAdmin);
  const load = (fresh = false) => {
    setLoading(true);
    api.aiInsights(fresh).then(
      (x) => {
        setA(x);
        setError(null);
      },
      (e: Error) => setError(e.message),
    ).finally(() => setLoading(false));
  };
  useEffect(() => load(), []);
  const [lit, setLit] = useState<Lit | null>(null);
  const [, go] = useLocation();
  const asked = new URLSearchParams(useSearch()).get("tab");
  const tab = TABS.find(([t]) => t === asked)?.[0] ?? "map";
  const setTab = (t: Tab) => go(t === "map" ? "/ai" : `/ai?tab=${t}`, { replace: true });

  if (error) return <Empty>{error}</Empty>;
  if (!a) {
    return (
      <div className="flex flex-col items-center gap-2 py-16 text-sm text-muted">
        <Spinner /> mapping the sounds … (the first time after a start takes a minute)
      </div>
    );
  }
  const k = a.clusters.length;
  const pct = a.total ? (100 * a.tracks) / a.total : 0;
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <PageTitle
        sub={`what the sound (${a.model.split("/").pop()}) says about the collection · ${new Date(a.computed).toLocaleString([], { dateStyle: "short", timeStyle: "short" })}`}
        actions={
          admin && (
            <IconButton label="compute again" onClick={() => load(true)} disabled={loading}>
              {loading ? <Spinner className="size-4" /> : <RefreshCw size={16} />}
            </IconButton>
          )
        }
      >
        ai atlas
      </PageTitle>
      <Tabs<Tab> value={tab} onChange={setTab} tabs={TABS} />
      <div className="mx-auto grid w-full grid-cols-[minmax(0,1fr)] max-w-5xl gap-6 px-4 pb-10">
        {tab === "genres" && <GenresTab a={a} />}
        {tab === "labels" && <LabelsTab a={a} />}
        {tab === "years" && <YearsTab a={a} />}
        {tab === "duplicates" && <DuplicatesTab />}
        {tab === "listening" && (
          <ListeningTab
            onShow={(l) => {
              setLit(l);
              setTab("map");
            }}
          />
        )}
        {tab === "map" && (
          <>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          <Tile label="tracks analysed" value={number(a.tracks)} sub={`of ${number(a.total)} · ${pct.toFixed(pct < 1 ? 2 : 1)} %`} />
          <Tile label="releases with sound" value={number(a.releases)} sub={a.mapped ? `${number(a.mapped)} on the map` : undefined} />
          <Tile label="sound clusters" value={String(k)} sub={a.labeled ? "named by the model" : "no names (embedder?)"} />
          <Tile label="genres compared" value={String(a.genres.length)} sub="with 3+ releases" />
        </div>

        {a.sample < 3 ? (
          <p className="text-sm text-muted">
            not enough analysed yet: start the analysis under settings › ai search; the map fills as it goes.
          </p>
        ) : (
          <>
            <section>
              <h2 className="mb-1 text-sm font-semibold">sound map</h2>
              <p className="mb-2 text-xs text-muted">every analysed release a dot; the closer, the more alike they sound. colours: the clusters below.</p>
              <SoundMap a={a} focus={focus} setFocus={setFocus} lit={lit} onUnlit={() => setLit(null)} />
            </section>

            <section>
              <h2 className="mb-2 text-sm font-semibold">sound clusters</h2>
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                {a.clusters.map((c) => (
                  <div
                    key={c.id}
                    id={`cluster-${c.id}`}
                    className="rounded-lg border border-line bg-panel p-3"
                    onMouseEnter={() => setFocus(c.id)}
                    onMouseLeave={() => setFocus(null)}
                  >
                    <div className="flex items-center gap-2">
                      <span className="size-3 shrink-0 rounded-full" style={{ background: hue(c.id, k) }} />
                      <span className="min-w-0 flex-1 truncate font-medium">{c.tags?.join(" · ") ?? `cluster ${c.id + 1}`}</span>
                      <span className="text-xs text-muted">{number(c.size)} releases</span>
                      <IconButton label="play a mix of this cluster" className="size-7 shrink-0" onClick={() => playClusterMix(a, c.id)}>
                        <Shuffle size={14} />
                      </IconButton>
                    </div>
                    {c.genres.length > 0 && (
                      <div className="mt-1 text-xs text-muted">
                        tagged: {c.genres.map((g) => `${g.name} ${g.count}`).join(" · ")}
                      </div>
                    )}
                    <div className="mt-2 grid gap-0.5">
                      {c.releases.map((r) => (
                        <ReleaseLink key={r.id} r={r} />
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            </section>

            {a.bridges.length > 0 && (
              <section>
                <h2 className="mb-1 text-sm font-semibold">bridges</h2>
                <p className="mb-2 text-xs text-muted">releases of different genres and labels that sound most alike.</p>
                <div className="grid grid-cols-1 gap-1.5">
                  {a.bridges.map((b) => (
                    <div key={`${b.a.id}-${b.b.id}`} className="grid items-center gap-1 rounded-md border border-line bg-panel px-2 py-1 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)]">
                      <div className="min-w-0">
                        <ReleaseLink r={b.a} />
                        <div className="pl-8 text-[11px] text-accent">{b.a.genre}</div>
                      </div>
                      <div className="flex items-center justify-center gap-1 text-xs text-muted">
                        <ArrowLeftRight size={13} /> {Math.round(b.score * 100)} %
                      </div>
                      <div className="min-w-0">
                        <ReleaseLink r={b.b} />
                        <div className="pl-8 text-[11px] text-accent">{b.b.genre}</div>
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}

          </>
        )}
          </>
        )}
      </div>
    </div>
  );
}
