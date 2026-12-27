import { AudioLines } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api } from "../api/client";
import type { GroupSound as Sound } from "../api/types";
import { useAppStore } from "../stores/app";
import { MoodBars, signatureText } from "./MoodBars";

/** On a label or artist page: which others sound like it, on a tap how it sounds itself. */
export function GroupSound({ kind, id }: { kind: "labels" | "artists"; id: number }) {
  const ai = useAppStore((s) => !!s.ai?.enabled);
  const [g, setG] = useState<Sound | null>(null);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    setG(null);
    if (!ai) return;
    const ac = new AbortController();
    api.aiGroup(kind, id, ac.signal).then(setG, () => {});
    return () => ac.abort();
  }, [ai, kind, id]);
  if (!g || !g.releases || (!g.similar.length && !g.moods)) return null;
  return (
    <div className="shrink-0 px-4 pb-2">
      <div className="flex min-w-0 items-center gap-1.5 text-xs">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          title="how it sounds"
          className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-1 ${open ? "border-accent text-accent" : "border-line text-muted hover:text-fg"}`}
        >
          <AudioLines size={13} /> sounds like
        </button>
        <div className="flex min-w-0 gap-1.5 overflow-x-auto">
          {g.similar.map((x) => (
            <Link
              key={x.id}
              href={`/${kind}/${x.id}`}
              title={`${Math.round((x.score ?? 0) * 100)} % alike · ${x.releases} releases analysed`}
              className="shrink-0 whitespace-nowrap rounded-full bg-elev px-2.5 py-1 hover:text-accent"
            >
              {x.name}
            </Link>
          ))}
        </div>
      </div>
      {open && (
        <div className="mt-2 rounded-lg border border-line bg-panel p-3">
          {g.moods && <MoodBars moods={g.moods} />}
          <div className="mt-2 text-[11px] text-muted">
            {g.releases > 1 ? `${signatureText(g.signature)} (its releases are ${Math.round(g.signature * 100)} % alike) · ` : ""}
            from {g.releases} analysed release{g.releases === 1 ? "" : "s"}
          </div>
        </div>
      )}
    </div>
  );
}
