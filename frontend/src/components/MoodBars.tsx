import { moodAxes } from "./atlasLib";

/** Where a sound stands between calm and energetic, …: 50 (the mark) is the middle of the collection. */
export function MoodBars({ moods, className = "" }: { moods: number[]; className?: string }) {
  return (
    <div className={`grid gap-x-6 gap-y-1.5 sm:grid-cols-2 ${className}`}>
      {moodAxes.map((x, i) => {
        const v = moods[i] ?? 50;
        return (
          <div
            key={x.id}
            className="grid grid-cols-[5.5rem_minmax(0,1fr)_4.5rem] items-center gap-2 text-xs"
            title={`${v} of 100 (50: the middle of the collection)`}
          >
            <span className={`text-right ${v < 45 ? "text-fg" : "text-muted"}`}>{x.low}</span>
            <span className="relative h-2 rounded-full bg-elev" role="img" aria-label={`${x.low} to ${x.high}: ${v} of 100`}>
              <span className="absolute inset-y-0 left-1/2 w-px bg-muted/60" />
              <span className="absolute top-1/2 size-3 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-bg bg-accent" style={{ left: `${v}%` }} />
            </span>
            <span className={v > 55 ? "text-fg" : "text-muted"}>{x.high}</span>
          </div>
        );
      })}
    </div>
  );
}

/** "a clear sound of its own", … for a signature (0..1) */
export const signatureText = (s: number) => (s >= 0.85 ? "a very clear sound" : s >= 0.7 ? "a clear sound" : s >= 0.5 ? "several sounds" : "all kinds of sounds");
