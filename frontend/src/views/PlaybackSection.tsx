import { Check } from "lucide-react";
import { QUALITIES, constrained, effectiveProfile, networkInfo, useQualityStore } from "../player/quality";

/** settings > playback: quality per browser (the last choice is also the start value for new ones). */
export function PlaybackSection() {
  const quality = useQualityStore((s) => s.quality);
  const forceMobile = useQualityStore((s) => s.forceMobile);
  const server = useQualityStore((s) => s.serverCanTranscode);
  useQualityStore((s) => s.networkRev); // re-render when the network changes
  const eff = effectiveProfile();
  const effLabel = eff === "original" ? "original" : QUALITIES.find((q) => q.name === eff)?.label;
  return (
    <div className="grid gap-3">
      <div className="grid gap-1" role="radiogroup" aria-label="quality">
        {QUALITIES.map((q) => {
          const off = !server && q.name !== "original";
          return (
            <button
              key={q.name}
              type="button"
              role="radio"
              aria-checked={quality === q.name}
              disabled={off}
              onClick={() => useQualityStore.getState().setQuality(q.name)}
              className={`flex items-center gap-3 rounded-md border px-3 py-2 text-left hover:bg-elev disabled:opacity-40 disabled:hover:bg-transparent ${
                quality === q.name ? "border-accent" : "border-line"
              }`}
            >
              <span className="w-24 shrink-0 font-mono text-xs">{q.label}</span>
              <span className="flex-1 text-xs text-muted">{q.desc}</span>
              {quality === q.name && <Check size={14} className="text-accent" />}
            </button>
          );
        })}
      </div>
      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={forceMobile}
          disabled={!server}
          onChange={(e) => useQualityStore.getState().setForceMobile(e.currentTarget.checked)}
        />
        force transcode on mobile
        <span className="text-xs text-muted">(auto, for browsers without a network api: touch devices count as mobile)</span>
      </label>
      <dl className="grid gap-0.5 font-mono text-xs">
        <div className="flex gap-4">
          <dt className="w-36 shrink-0 text-muted">network</dt>
          <dd>
            {networkInfo()}
            {quality === "auto" && (constrained() ? " · mobile" : " · not mobile")}
          </dd>
        </div>
        <div className="flex gap-4">
          <dt className="w-36 shrink-0 text-muted">this browser plays</dt>
          <dd>{effLabel}</dd>
        </div>
        {!server && <p className="text-muted">the server has no transcoder (ffmpeg): only the original plays.</p>}
        <p className="text-muted">applies from the next track on; cast devices always get the original.</p>
      </dl>
    </div>
  );
}
