import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api } from "../api/client";
import type { ScanStatus } from "../api/types";
import { number } from "../lib/format";
import { useAppStore } from "../stores/app";

/** Small "scan running" pill (admins only); polls every 3 s while a scan runs, else every 20 s. */
export function ScanBadge({ className = "" }: { className?: string }) {
  const isAdmin = useAppStore((s) => s.user?.isAdmin);
  const [cur, setCur] = useState<ScanStatus["current"] | null>(null);
  useEffect(() => {
    if (!isAdmin) return;
    let alive = true;
    let timer: ReturnType<typeof setTimeout>;
    const poll = () =>
      api.scanStatus().then(
        (s) => {
          if (!alive) return;
          setCur(s.current.running ? s.current : null);
          timer = setTimeout(poll, s.current.running ? 3000 : 20000);
        },
        () => alive && (timer = setTimeout(poll, 20000)),
      );
    poll();
    return () => {
      alive = false;
      clearTimeout(timer);
    };
  }, [isAdmin]);
  if (!cur) return null;
  return (
    <Link
      href="/settings"
      title={cur.current ?? ""}
      className={`inline-flex min-w-0 items-center gap-2 rounded-full border border-accent/40 bg-sel px-3 py-1 text-xs text-accent ${className}`}
    >
      <RefreshCw size={13} className="shrink-0 animate-spin" />
      <span className="truncate">
        scanning · {number(cur.files)} files{cur.added ? ` · +${number(cur.added)} new` : ""}
      </span>
    </Link>
  );
}
