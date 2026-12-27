import { Heart, Loader2 } from "lucide-react";
import type { ButtonHTMLAttributes, ReactNode } from "react";
import type { Badge as BadgeT } from "../lib/format";
import type { FavKind } from "../api/client";
import { favKey, useAppStore } from "../stores/app";

export function IconButton({
  label,
  children,
  className = "",
  active = false,
  ...rest
}: { label: string; children: ReactNode; active?: boolean } & ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      className={`inline-flex size-10 shrink-0 items-center justify-center rounded-full transition-colors hover:bg-elev disabled:opacity-40 ${
        active ? "text-accent" : "text-fg"
      } ${className}`}
      {...rest}
    >
      {children}
    </button>
  );
}

export function Badge({ b }: { b: BadgeT | null }) {
  if (!b) return null;
  const cls =
    b.kind === "hires"
      ? "border-hires/50 text-hires"
      : b.kind === "flac"
        ? "border-accent/50 text-accent"
        : "border-line text-muted";
  return <span className={`shrink-0 rounded border px-1.5 py-px font-mono text-[10px] leading-4 tracking-tight ${cls}`}>{b.text}</span>;
}

export function FavButton({ kind, id, className = "" }: { kind: FavKind; id: number; className?: string }) {
  const on = useAppStore((s) => s[favKey[kind]].has(id));
  const toggle = useAppStore((s) => s.toggleFavorite);
  return (
    <IconButton
      label={on ? "unfavorite" : "favorite"}
      active={on}
      className={className}
      onClick={(e) => {
        e.stopPropagation();
        toggle(kind, id);
      }}
    >
      <Heart size={18} fill={on ? "currentColor" : "none"} />
    </IconButton>
  );
}

export function Spinner({ className = "" }: { className?: string }) {
  return <Loader2 className={`animate-spin text-muted ${className}`} size={18} aria-label="loading" />;
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="px-6 py-16 text-center text-sm text-muted">{children}</div>;
}

export function Eq({ playing }: { playing: boolean }) {
  return (
    <span className={`eq inline-flex h-3 items-end ${playing ? "" : "paused"}`} aria-hidden>
      <span />
      <span />
      <span />
    </span>
  );
}

export function SkeletonRow({ height }: { height: number }) {
  return (
    <div className="flex items-center gap-3 px-4" style={{ height }}>
      <div className="h-3 w-2/3 animate-pulse rounded bg-elev" />
    </div>
  );
}
