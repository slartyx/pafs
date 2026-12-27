import { SendHorizontal, Trash2 } from "lucide-react";
import { Fragment, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { ChatMessage } from "../api/types";
import { Avatar } from "../components/Online";
import { NowPlayingLine } from "../components/NowPlaying";
import { setSharingListening, sharingListening } from "../player/nowPlaying";
import { Spinner } from "../components/ui";
import { useAppStore } from "../stores/app";
import { useChatStore } from "../stores/chat";
import { date, time } from "../lib/format";
import { PageTitle } from "./views";

const MAX = 1000;
const GROUP_MS = 5 * 60 * 1000; // consecutive messages of one person within 5 min share a header


function dayLabel(d: Date) {
  const today = new Date();
  const y = new Date(today);
  y.setDate(today.getDate() - 1);
  if (d.toDateString() === today.toDateString()) return "today";
  if (d.toDateString() === y.toDateString()) return "yesterday";
  return date(d.toISOString());
}

/** Text with clickable http(s) links; everything else stays plain text (React escapes it). */
function Linkified({ text }: { text: string }) {
  const parts: ReactNode[] = [];
  const re = /https?:\/\/[^\s<>"]+[^\s<>".,;:!?)\]]/g;
  let last = 0;
  for (const m of text.matchAll(re)) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    parts.push(
      <a key={m.index} href={m[0]} target="_blank" rel="noopener noreferrer nofollow" className="text-accent underline underline-offset-2 break-all">
        {m[0]}
      </a>,
    );
    last = m.index + m[0].length;
  }
  parts.push(text.slice(last));
  return <>{parts}</>;
}

export function ChatView() {
  const me = useAppStore((s) => s.user);
  const notify = useAppStore((s) => s.notify);
  const online = useChatStore((s) => s.online);
  const messages = useChatStore((s) => s.messages);
  const hasMore = useChatStore((s) => s.hasMore);
  const connected = useChatStore((s) => s.connected);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);
  const [clearing, setClearing] = useState(false);
  const scroller = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);
  const prevHeight = useRef<number | null>(null);
  const input = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    if (!confirmClear) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !clearing) setConfirmClear(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [confirmClear, clearing]);

  // the view counts as "reading" while it is open and the tab is visible
  useEffect(() => {
    const st = useChatStore.getState();
    const update = () => st.setViewing(document.visibilityState === "visible");
    update();
    document.addEventListener("visibilitychange", update);
    return () => {
      document.removeEventListener("visibilitychange", update);
      st.setViewing(false);
    };
  }, []);

  // stick to the bottom for new messages; keep the position when older ones are prepended
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (prevHeight.current !== null) {
      el.scrollTop += el.scrollHeight - prevHeight.current;
      prevHeight.current = null;
    } else if (atBottom.current || messages.at(-1)?.userId === me?.id) {
      el.scrollTop = el.scrollHeight;
    }
  }, [messages, me?.id]);

  const older = async () => {
    if (!scroller.current) return;
    setLoadingOlder(true);
    prevHeight.current = scroller.current.scrollHeight;
    try {
      await useChatStore.getState().loadOlder();
    } catch (e) {
      prevHeight.current = null;
      notify((e as Error).message);
    } finally {
      setLoadingOlder(false);
    }
  };

  const send = async () => {
    const body = text.trim();
    if (!body || sending) return;
    setSending(true);
    try {
      const m = await api.postChat(body);
      useChatStore.getState().received(m);
      setText("");
      input.current?.focus();
    } catch (e) {
      notify((e as Error).message === "too many messages, wait a moment" ? "slow down – wait a moment" : (e as Error).message);
    } finally {
      setSending(false);
    }
  };

  const remove = async (m: ChatMessage) => {
    if (!confirm("delete message?")) return;
    try {
      await api.deleteChat(m.id);
      useChatStore.getState().removed(m.id);
    } catch (e) {
      notify((e as Error).message);
    }
  };

  const clearAll = async () => {
    if (clearing) return;
    setClearing(true);
    try {
      await api.clearChat();
      useChatStore.getState().cleared();
      setConfirmClear(false);
      notify("chat emptied");
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setClearing(false);
    }
  };

  // auto-grow the input up to ~6 lines
  useLayoutEffect(() => {
    const el = input.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 160)}px`;
  }, [text]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageTitle
        sub={connected ? `${online.length} online` : "connecting…"}
        actions={
          <div className="flex flex-wrap items-center gap-3">
            <ShareToggle />
            {me?.isAdmin && messages.length > 0 && (
              <button
                type="button"
                onClick={() => setConfirmClear(true)}
                className="inline-flex items-center gap-1.5 rounded-md border border-line px-2.5 py-1 text-xs text-muted transition-colors hover:border-red-500/50 hover:bg-red-500/10 hover:text-red-500"
              >
                <Trash2 size={13} />
                empty chat
              </button>
            )}
          </div>
        }
      >
        chat
      </PageTitle>
      {confirmClear && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
          onClick={() => !clearing && setConfirmClear(false)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && !clearing) setConfirmClear(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="empty-chat-title"
            className="w-full max-w-sm rounded-xl border border-line bg-panel p-5 shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <h3 id="empty-chat-title" className="text-base font-semibold text-fg">
              empty chat?
            </h3>
            <p className="mt-2 text-sm text-muted">
              delete all chat messages for everyone? this cannot be undone.
            </p>
            <div className="mt-5 flex justify-end gap-2">
              <button
                type="button"
                disabled={clearing}
                onClick={() => setConfirmClear(false)}
                className="rounded-md border border-line px-3 py-1.5 text-xs text-muted hover:bg-elev hover:text-fg disabled:opacity-50"
              >
                cancel
              </button>
              <button
                type="button"
                disabled={clearing}
                onClick={clearAll}
                className="inline-flex items-center gap-1.5 rounded-md bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-500 disabled:opacity-50"
              >
                {clearing ? <Spinner className="!text-white" /> : <Trash2 size={13} />}
                empty chat
              </button>
            </div>
          </div>
        </div>
      )}
      <div className="grid max-h-56 shrink-0 gap-2 overflow-y-auto px-4 pb-3 sm:grid-cols-2" aria-label="online">
        {online.map((u) => (
          <div key={u.id} className="flex min-w-0 items-center gap-2 rounded-lg bg-elev px-2 py-1.5" title={`online since ${time(new Date(u.since))}`}>
            <Avatar name={u.username} size={30} online />
            <div className="min-w-0 flex-1">
              <div className="text-sm">
                {u.username}
                {u.id === me?.id && <span className="ml-1 text-xs text-muted">(you)</span>}
              </div>
              {u.nowPlaying ? (
                <NowPlayingLine np={u.nowPlaying} mine={u.id === me?.id} />
              ) : (
                <div className="text-xs text-muted">idle</div>
              )}
            </div>
          </div>
        ))}
      </div>

      <div
        ref={scroller}
        className="min-h-0 flex-1 overflow-y-auto border-t border-line px-4 py-3"
        onScroll={(e) => {
          const el = e.currentTarget;
          atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        <div className="mx-auto max-w-3xl">
          {hasMore && (
            <div className="mb-3 flex justify-center">
              <button type="button" onClick={older} disabled={loadingOlder} className="rounded-full border border-line px-3 py-1 text-xs text-muted hover:bg-elev hover:text-fg">
                {loadingOlder ? <Spinner /> : "load older"}
              </button>
            </div>
          )}
          {messages.length === 0 && <p className="py-10 text-center text-sm text-muted">no messages yet</p>}
          {messages.map((m, i) => {
            const d = new Date(m.createdAt);
            const prev = messages[i - 1];
            const pd = prev && new Date(prev.createdAt);
            const newDay = !pd || pd.toDateString() !== d.toDateString();
            const grouped = !newDay && prev.username === m.username && d.getTime() - pd.getTime() < GROUP_MS;
            const mine = m.userId === me?.id;
            return (
              <Fragment key={m.id}>
                {newDay && (
                  <div className="my-3 flex items-center gap-3 text-[11px] tracking-wide text-muted">
                    <span className="h-px flex-1 bg-line" />
                    {dayLabel(d)}
                    <span className="h-px flex-1 bg-line" />
                  </div>
                )}
                <div className={`group flex gap-3 rounded-md px-2 hover:bg-elev/60 ${grouped ? "py-0.5" : "mt-2 py-1"}`}>
                  <div className="w-8 shrink-0">{!grouped && <Avatar name={m.username} size={32} />}</div>
                  <div className="min-w-0 flex-1">
                    {!grouped && (
                      <div className="flex items-baseline gap-2">
                        <span className={`text-sm font-semibold ${mine ? "text-accent" : ""}`}>{m.username}</span>
                        <span className="text-[11px] text-muted">{time(d)}</span>
                      </div>
                    )}
                    <div className="whitespace-pre-wrap break-words text-sm leading-relaxed" title={grouped ? time(d) : undefined}>
                      <Linkified text={m.body} />
                    </div>
                  </div>
                  {(mine || me?.isAdmin) && (
                    <button
                      type="button"
                      aria-label="delete message"
                      title="delete"
                      onClick={() => remove(m)}
                      className="self-start rounded p-1 text-muted opacity-0 hover:text-red-500 focus:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-60"
                    >
                      <Trash2 size={14} />
                    </button>
                  )}
                </div>
              </Fragment>
            );
          })}
        </div>
      </div>

      <form
        className="shrink-0 border-t border-line px-4 py-3"
        onSubmit={(e) => {
          e.preventDefault();
          send();
        }}
      >
        <div className="mx-auto flex max-w-3xl items-end gap-2">
          <textarea
            ref={input}
            rows={1}
            value={text}
            maxLength={MAX}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              e.stopPropagation(); // no player shortcuts while typing
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                send();
              }
            }}
            placeholder="message…"
            title="enter: send · shift+enter: new line"
            aria-label="message"
            className="min-h-10 flex-1 resize-none rounded-2xl border border-line bg-elev px-4 py-2 text-sm outline-none placeholder:text-muted focus:border-accent"
          />
          <button
            type="submit"
            disabled={!text.trim() || sending}
            aria-label="send"
            className="inline-flex size-10 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg hover:brightness-110 disabled:opacity-40"
          >
            {sending ? <Spinner /> : <SendHorizontal size={18} />}
          </button>
        </div>
        {text.length > MAX - 100 && <div className="mx-auto mt-1 max-w-3xl text-right text-[11px] text-muted">{text.length} / {MAX}</div>}
      </form>
    </div>
  );
}

/** Whether the others may see what I am listening to (per browser, default on). */
function ShareToggle() {
  const [on, setOn] = useState(sharingListening);
  return (
    <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-muted" title="others see in the chat what you are listening to">
      <input
        type="checkbox"
        checked={on}
        onChange={(e) => {
          setOn(e.target.checked);
          setSharingListening(e.target.checked);
        }}
      />
      share what i play
    </label>
  );
}