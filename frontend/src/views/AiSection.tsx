import { FlaskConical, Play, Square } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { AiIndexStatus } from "../api/types";
import { Spinner } from "../components/ui";
import { number } from "../lib/format";
import { useAppStore } from "../stores/app";

const button = "inline-flex h-9 items-center gap-2 rounded-md border border-line px-3 text-sm hover:border-accent disabled:opacity-50";

function hours(ms: number) {
  const h = ms / 3_600_000;
  return h < 1 ? `${Math.round(h * 60)} min` : h < 48 ? `${h.toFixed(1)} h` : `${(h / 24).toFixed(1)} days`;
}

const time = (s: string) => new Date(s).toLocaleString([], { dateStyle: "short", timeStyle: "short" });

/**
 * settings > ai search (admins): how far the analysis for "similar" and the sound search is, and
 * start / stop of the nightly analysis the server runs itself (see backend api/ai_index.go).
 */
export function AiSection() {
  const [st, setSt] = useState<AiIndexStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const notify = useAppStore((s) => s.notify);
  useEffect(() => {
    let alive = true;
    const load = () => api.aiIndex().then((s) => alive && setSt(s), (e: Error) => alive && notify(e.message));
    load();
    const t = setInterval(() => !document.hidden && load(), 5000); // progress while the section is on screen
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [notify]);
  const act = async (a: "start" | "stop" | "test") => {
    setBusy(true);
    try {
      setSt(await api.aiIndexAction(a));
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  if (!st) return <Spinner />;
  if (!st.configured) {
    return (
      <p className="text-sm text-muted">
        off: set <span className="font-mono">PAFS_EMBED_URL</span> to the embedder service (the CLAP container) and restart the server.
      </p>
    );
  }
  const total = st.total ?? 0;
  const done = st.analysed ?? 0;
  const failed = st.failed ?? 0;
  const left = Math.max(0, total - done - failed);
  const pct = total ? (100 * (done + failed)) / total : 0;
  const last = st.last;
  const pace = last && last.done + last.failed > 0 ? last.perTrackMs : 0;
  const mbPerTrack = last && last.done > 0 ? last.mb / last.done : 1; // about 1 MB per 30 s excerpt
  let state: string;
  if (st.running === "test") state = "test run (200 random tracks) …";
  else if (st.running) state = `analysing since ${time(st.started!)}`;
  else if (!st.auto) state = "off";
  else if (left === 0) state = "on · everything analysed";
  else if (st.pausedUntil) state = `on · paused until ${time(st.pausedUntil)} (see last run)`;
  else if (st.inHours === false) state = `on · waits for the allowed hours (${st.hours})`;
  else state = "on · starts within a minute";
  return (
    <div className="grid gap-3 text-sm">
      <div>
        <div className="flex items-baseline justify-between gap-2 text-xs text-muted">
          <span>
            {number(done)} of {number(total)} tracks analysed{failed > 0 && ` · ${number(failed)} unreadable`}
          </span>
          <span className="font-mono">{pct.toFixed(pct < 1 ? 2 : 1)} %</span>
        </div>
        <div className="mt-1 h-2 overflow-hidden rounded-full bg-elev">
          <div className="h-full bg-accent" style={{ width: `${Math.min(100, pct)}%` }} />
        </div>
      </div>
      <div className="grid gap-1 text-xs">
        <div>
          <span className="text-muted">state:</span> <span className={st.running ? "text-accent" : ""}>{state}</span>
        </div>
        <div>
          <span className="text-muted">embedder:</span>{" "}
          {st.embedderError ? <span className="text-red-500">{st.embedderError}</span> : <span>ok · {st.model}</span>}
        </div>
        <div>
          <span className="text-muted">brakes:</span> {st.perSec} excerpts/s · hours {st.hours || "any time"}{" "}
          <span className="text-muted">(settings › server › ai search)</span>
        </div>
        {pace > 0 && left > 0 && (
          <div>
            <span className="text-muted">still to do:</span> {number(left)} tracks · about {hours(pace * left)} of analysis · reads about{" "}
            {((mbPerTrack * left) / 1024).toFixed(0)} GB from the shares
            {st.hours && <span className="text-muted"> (only in the allowed hours)</span>}
          </div>
        )}
        {last && (
          <div>
            <span className="text-muted">last run ({last.mode}):</span> {time(last.started)} – {time(last.finished)} · {number(last.done)} analysed
            {last.failed > 0 && `, ${number(last.failed)} unreadable`} · {last.mb > 0 || last.done === 0 ? last.mb : "< 1"} MB read{pace > 0 && ` · ${(pace / 1000).toFixed(2)} s per track`}
            {last.stopped && <span className="text-muted"> · {last.stopped}</span>}
            {last.error && <span className="text-red-500"> · {last.error}</span>}
          </div>
        )}
      </div>
      <div className="flex flex-wrap gap-2">
        {st.auto || st.running === "all" ? (
          <button type="button" className={button} disabled={busy} onClick={() => act("stop")}>
            <Square size={14} /> stop
          </button>
        ) : (
          <button type="button" className={button} disabled={busy || !!st.running} onClick={() => act("start")} title="analyse in the allowed hours, night after night">
            <Play size={14} /> start
          </button>
        )}
        <button type="button" className={button} disabled={busy || !!st.running} onClick={() => act("test")} title="200 random tracks now, for an estimate">
          <FlaskConical size={14} /> test 200
        </button>
      </div>
      <p className="text-xs text-muted">
        start: the server analyses the tracks without a vector by itself, only in the allowed hours, night after night until all are done (a scan goes first).
        Each track means one 30 s excerpt (about 1 MB) read from the share.
      </p>
    </div>
  );
}
