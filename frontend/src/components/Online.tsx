import { MessageCircle } from "lucide-react";
import { Link } from "wouter";
import type { OnlineUser } from "../api/types";
import { useAppStore } from "../stores/app";
import { useChatStore, useUnread } from "../stores/chat";

function hue(name: string) {
  let h = 0;
  for (const c of name) h = (h * 31 + c.charCodeAt(0)) % 360;
  return h;
}

/** Round initial in a color derived from the name; a green dot when online. */
export function Avatar({ name, size = 32, online = false, className = "" }: { name: string; size?: number; online?: boolean; className?: string }) {
  return (
    <span className={`relative inline-flex shrink-0 ${className}`} style={{ width: size, height: size }} title={name}>
      <span
        className="flex size-full items-center justify-center rounded-full font-semibold lowercase text-white"
        style={{ background: `hsl(${hue(name)} 55% 42%)`, fontSize: size * 0.42 }}
      >
        {[...name][0] ?? "?"}
      </span>
      {online && <span className="absolute -bottom-0.5 -right-0.5 size-2.5 rounded-full border-2 border-panel bg-emerald-500" />}
    </span>
  );
}

export function UnreadBadge({ n, className = "" }: { n: number; className?: string }) {
  if (n <= 0) return null;
  return (
    <span className={`inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-accent px-1 text-[10px] font-semibold leading-none text-accent-fg ${className}`}>
      {n > 99 ? "99+" : n}
    </span>
  );
}

/** TopBar: who is online (up to 4 faces + count) and unread chat messages; opens the chat. */
export function OnlineStack() {
  const online = useChatStore((s) => s.online);
  const unread = useUnread();
  const me = useAppStore((s) => s.user?.id);
  const others = online.filter((u) => u.id !== me);
  const shown: OnlineUser[] = [...online].sort((a, b) => Number(b.id !== me) - Number(a.id !== me)).slice(0, 4);
  return (
    <Link
      href="/chat"
      className="flex h-9 min-w-0 shrink-0 items-center gap-2 rounded-full border border-line px-2 text-xs text-muted hover:bg-elev hover:text-fg"
      title={online.length ? `online:\n${online.map((u) => u.username + (u.nowPlaying ? `  ♪ ${u.nowPlaying.title}${u.nowPlaying.artist ? " – " + u.nowPlaying.artist : ""}` : "")).join("\n")}` : "chat"}
    >
      <span className="flex -space-x-2">
        {shown.map((u) => (
          <Avatar key={u.id} name={u.username} size={24} className="rounded-full ring-2 ring-panel" />
        ))}
      </span>
      <span className="whitespace-nowrap">
        <span className="mr-1 inline-block size-2 rounded-full bg-emerald-500" />
        {others.length === 0 ? "only you" : `${online.length} online`}
      </span>
      <MessageCircle size={15} />
      <UnreadBadge n={unread} />
    </Link>
  );
}
