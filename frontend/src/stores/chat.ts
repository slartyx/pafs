import { create } from "zustand";
import { api } from "../api/client";
import type { ChatMessage, OnlineUser } from "../api/types";
import { useAppStore } from "./app";

/**
 * Chat wall + who is online, fed by one Server-Sent Events stream per tab (see useChatConnection).
 * "Read up to" is remembered per user in this browser; unread counts other people's messages.
 */
interface ChatState {
  online: OnlineUser[];
  onlineAt: number; // when the last presence event arrived (now-playing positions are as of then)
  messages: ChatMessage[];
  hasMore: boolean;
  connected: boolean;
  lastRead: number;
  viewing: boolean; // the chat view is open and visible

  setOnline(o: OnlineUser[]): void;
  setConnected(c: boolean): void;
  reload(): Promise<void>;
  loadOlder(): Promise<void>;
  received(m: ChatMessage): void;
  removed(id: number): void;
  cleared(): void;
  markRead(): void;
  setViewing(v: boolean): void;
  reset(): void;
}

const readKey = () => `pafs.chatRead.${useAppStore.getState().user?.id ?? 0}`;

/** null on the first visit in this browser: then the existing history counts as read. */
function loadRead(): number | null {
  try {
    const v = localStorage.getItem(readKey());
    return v === null ? null : Number(v) || 0;
  } catch {
    return 0;
  }
}

export const useChatStore = create<ChatState>()((set, get) => ({
  online: [],
  onlineAt: 0,
  messages: [],
  hasMore: false,
  connected: false,
  lastRead: 0,
  viewing: false,

  setOnline(online) {
    set({ online, onlineAt: Date.now() });
  },
  setConnected(connected) {
    set({ connected });
  },

  async reload() {
    const msgs = await api.chatMessages();
    const read = loadRead();
    set({ messages: msgs, hasMore: msgs.length === 50, lastRead: read ?? 0 });
    if (read === null || get().viewing) get().markRead();
  },

  async loadOlder() {
    const first = get().messages[0];
    if (!first) return;
    const older = await api.chatMessages(first.id);
    set((s) => ({ messages: [...older, ...s.messages], hasMore: older.length === 50 }));
  },

  received(m) {
    if (get().messages.some((x) => x.id === m.id)) return;
    set((s) => ({ messages: [...s.messages, m].slice(-500) }));
    const me = useAppStore.getState().user;
    if (get().viewing) get().markRead();
    else if (m.userId !== me?.id) {
      const body = m.body.replace(/\s+/g, " ");
      useAppStore.getState().notify(`💬 ${m.username}: ${body.length > 70 ? body.slice(0, 70) + "…" : body}`);
    }
  },

  removed(id) {
    set((s) => ({ messages: s.messages.filter((m) => m.id !== id) }));
  },

  cleared() {
    set({ messages: [], hasMore: false, lastRead: 0 });
  },

  markRead() {
    const last = get().messages.at(-1)?.id ?? 0;
    if (last <= get().lastRead) return;
    try {
      localStorage.setItem(readKey(), String(last));
    } catch {
      /* blocked */
    }
    set({ lastRead: last });
  },

  setViewing(viewing) {
    set({ viewing });
    if (viewing) get().markRead();
  },

  reset() {
    set({ online: [], messages: [], hasMore: false, connected: false, lastRead: 0 });
  },
}));

/** Other people's messages after the last one this browser has seen. */
export function useUnread(): number {
  const me = useAppStore((s) => s.user?.id);
  return useChatStore((s) => s.messages.reduce((n, m) => (m.id > s.lastRead && m.userId !== me ? n + 1 : n), 0));
}
