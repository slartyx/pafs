import { useEffect, useRef, useSyncExternalStore } from "react";
import { clock } from "../../lib/format";
import { output } from "../../player/output";
import { playerControls } from "../../player/useAudioController";
import { usePlayerStore } from "../../stores/player";

/** Re-renders once per second at most, and only itself. */
export function TimeText({ kind, className = "" }: { kind: "current" | "duration" | "remaining"; className?: string }) {
  const t = useSyncExternalStore(output.subscribeTime, output.getTimeSnapshot);
  const v = kind === "current" ? clock(t.current) : kind === "duration" ? clock(t.duration) : "-" + clock(t.duration - t.current);
  return <span className={`font-mono text-[11px] tabular-nums text-muted ${className}`}>{v}</span>;
}

/**
 * Seek bar. Its position is written straight to the DOM from a requestAnimationFrame loop
 * (only while playing): no React state, so nothing else renders during playback.
 */
export function ProgressBar({ className = "" }: { className?: string }) {
  const ref = useRef<HTMLInputElement>(null);
  const dragging = useRef(false);
  const playing = usePlayerStore((s) => s.isPlaying);
  const snap = useSyncExternalStore(output.subscribeTime, output.getTimeSnapshot);

  const paint = () => {
    const el = ref.current;
    if (!el || dragging.current) return;
    const d = output.duration;
    const t = output.currentTime;
    el.max = String(d || 1);
    el.value = String(t);
    el.style.setProperty("--p", d ? `${(t / d) * 100}%` : "0%");
  };

  useEffect(() => {
    paint(); // paused: repaint on seek / track change
  }, [snap]);

  useEffect(() => {
    if (!playing) return;
    let raf = 0;
    const loop = () => {
      paint();
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);
    return () => cancelAnimationFrame(raf);
  }, [playing]);

  return (
    <input
      ref={ref}
      type="range"
      className={`seek w-full ${className}`}
      min={0}
      step={0.1}
      defaultValue={0}
      aria-label="position"
      onPointerDown={() => (dragging.current = true)}
      onInput={(e) => {
        const el = e.currentTarget;
        el.style.setProperty("--p", `${(Number(el.value) / Number(el.max || 1)) * 100}%`);
      }}
      onChange={(e) => {
        playerControls.seek(Number(e.currentTarget.value));
        dragging.current = false;
      }}
      onPointerUp={() => (dragging.current = false)}
      onKeyDown={(e) => e.stopPropagation()}
    />
  );
}

/** Thin, non-interactive progress line (mini player). */
export function ProgressLine() {
  const ref = useRef<HTMLDivElement>(null);
  const playing = usePlayerStore((s) => s.isPlaying);
  const snap = useSyncExternalStore(output.subscribeTime, output.getTimeSnapshot);
  const paint = () => {
    const d = output.duration;
    if (ref.current) ref.current.style.transform = `scaleX(${d ? output.currentTime / d : 0})`;
  };
  useEffect(paint, [snap]);
  useEffect(() => {
    if (!playing) return;
    let raf = 0;
    const loop = () => {
      paint();
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);
    return () => cancelAnimationFrame(raf);
  }, [playing]);
  return (
    <div className="h-0.5 w-full bg-line">
      <div ref={ref} className="h-full w-full origin-left bg-accent" style={{ transform: "scaleX(0)" }} />
    </div>
  );
}
