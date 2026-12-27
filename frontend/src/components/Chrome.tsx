import { Heart, Home, Library, MessageCircle, Moon, Search, Settings, Sun, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useSearch } from "wouter";
import { useAppStore } from "../stores/app";
import { IconButton } from "./ui";
import { ScanBadge } from "./ScanBadge";
import { OnlineStack, UnreadBadge } from "./Online";
import { isDark } from "../lib/themes";
import { useUnread } from "../stores/chat";

/** Debounced live search: typing updates /search?q=… after 250 ms. "/" focuses it. */
export function SearchBar({ autoFocus = false }: { autoFocus?: boolean }) {
  const [loc, navigate] = useLocation();
  const params = new URLSearchParams(useSearch());
  const urlQ = params.get("q") ?? "";
  const mode = params.get("mode"); // "ai" = AI sound search, kept while typing
  const onSearch = loc === "/search";
  const [q, setQ] = useState(onSearch ? urlQ : "");
  const ref = useRef<HTMLInputElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    if (onSearch && urlQ !== q && document.activeElement !== ref.current) setQ(urlQ);
  }, [urlQ, onSearch]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (e.key === "/" && t.tagName !== "INPUT" && t.tagName !== "TEXTAREA") {
        e.preventDefault();
        ref.current?.focus();
        ref.current?.select();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const update = (v: string) => {
    setQ(v);
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => {
      const target = `/search?q=${encodeURIComponent(v.trim())}${onSearch && mode ? `&mode=${mode}` : ""}`;
      navigate(target, { replace: onSearch });
    }, 250);
  };

  return (
    <div className="relative w-full">
      <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
      <input
        ref={ref}
        type="search"
        enterKeyHint="search"
        autoFocus={autoFocus}
        value={q}
        onChange={(e) => update(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            update("");
            ref.current?.blur();
          }
          e.stopPropagation();
        }}
        placeholder="search…  ( / )"
        className="h-10 w-full rounded-full border border-line bg-elev pl-9 pr-9 text-sm outline-none placeholder:text-muted focus:border-accent [&::-webkit-search-cancel-button]:hidden"
        aria-label="search"
      />
      {q && (
        <button type="button" aria-label="clear search" onClick={() => update("")} className="absolute right-2 top-1/2 -translate-y-1/2 rounded-full p-1 text-muted hover:text-fg">
          <X size={15} />
        </button>
      )}
    </div>
  );
}

export function TopBar() {
  const theme = useAppStore((s) => s.theme);
  const toggleTheme = useAppStore((s) => s.toggleTheme);
  return (
    <div className="flex w-full max-w-full min-w-0 shrink-0 items-center gap-2 overflow-hidden border-b border-line px-4 py-2">
      <div className="min-w-0 max-w-2xl flex-1">
        <SearchBar />
      </div>
      <div className="flex min-w-0 shrink-0 items-center justify-end gap-2">
        <ScanBadge />
        <OnlineStack />
      </div>
      <IconButton label={isDark(theme) ? "light theme" : "dark theme"} onClick={toggleTheme}>
        {isDark(theme) ? <Sun size={18} /> : <Moon size={18} />}
      </IconButton>
    </div>
  );
}

const TABS: [string, string, typeof Home, (loc: string) => boolean][] = [
  ["/", "dirs", Home, (l) => l === "/" || l.startsWith("/f/")],
  ["/search", "search", Search, (l) => l.startsWith("/search")],
  ["/library", "library", Library, (l) => ["/library", "/releases", "/artists", "/labels", "/genres", "/audiobooks", "/history", "/playlists", "/generator", "/wanted", "/ai"].some((p) => l.startsWith(p))],
  ["/favorites", "favorites", Heart, (l) => l.startsWith("/favorites")],
  ["/chat", "chat", MessageCircle, (l) => l.startsWith("/chat")],
  ["/settings", "more", Settings, (l) => l.startsWith("/settings")],
];

export function BottomNav() {
  const [loc] = useLocation();
  const unread = useUnread();
  return (
    <nav className="flex w-full max-w-full min-w-0 shrink-0 overflow-hidden border-t border-line bg-panel pb-safe" aria-label="navigation">
      {TABS.map(([href, label, Icon, match]) => {
        const active = match(loc);
        return (
          <Link
            key={href}
            href={href}
            className={`relative flex h-14 min-w-0 flex-1 flex-col items-center justify-center gap-0.5 truncate text-[11px] ${active ? "text-accent" : "text-muted"}`}
            aria-current={active ? "page" : undefined}
          >
            <Icon size={21} />
            {label}
            {href === "/chat" && <UnreadBadge n={unread} className="absolute left-1/2 top-1.5 ml-1.5" />}
          </Link>
        );
      })}
    </nav>
  );
}

export function Toast() {
  const toast = useAppStore((s) => s.toast);
  if (!toast) return null;
  return (
    <div className="pointer-events-none fixed inset-x-0 bottom-36 z-[60] flex justify-center px-4 lg:bottom-24" role="status">
      <div className="rounded-full bg-fg px-4 py-2 text-sm text-bg shadow-lg">{toast}</div>
    </div>
  );
}
