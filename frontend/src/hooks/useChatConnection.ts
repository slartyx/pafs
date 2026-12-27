import { useEffect } from "react";
import { api } from "../api/client";
import type { CastDevice, CastStatus, ChatMessage, OnlineUser } from "../api/types";
import { BROWSER_DEVICE, useCastStore } from "../stores/cast";
import { useChatStore } from "../stores/chat";
import { loadCast, onCastStatus } from "../player/cast";
import { TAB_ID, reportNowPlaying, watchNowPlaying } from "../player/nowPlaying";

/**
 * One live stream per tab: presence, new and deleted chat messages, cast devices and status. EventSource reconnects by
 * itself after network errors; when the server refused the stream (e.g. session expired) it
 * stays closed, so we check the session and try again later.
 */
export function useChatConnection() {
  useEffect(() => {
    const st = useChatStore.getState();
    let es: EventSource | null = null;
    let retry: ReturnType<typeof setTimeout> | null = null;
    let alive = true;

    const connect = () => {
      es = new EventSource(`/api/chat/events?tab=${TAB_ID}`);
      es.onopen = () => {
        st.setConnected(true);
        st.reload().catch(() => {}); // catch up on what was missed while offline
        reportNowPlaying(true); // the server forgets it when the stream ends
        loadCast(); // devices, and what changed on them while offline
      };
      es.onerror = () => {
        st.setConnected(false);
        if (es?.readyState === EventSource.CLOSED && alive) {
          es = null;
          api.me().catch(() => {}); // a 401 here logs the tab out
          retry = setTimeout(connect, 10000);
        }
      };
      es.addEventListener("presence", (e) => st.setOnline(JSON.parse((e as MessageEvent).data) as OnlineUser[]));
      es.addEventListener("message", (e) => st.received(JSON.parse((e as MessageEvent).data) as ChatMessage));
      es.addEventListener("delete", (e) => st.removed((JSON.parse((e as MessageEvent).data) as { id: number }).id));
      es.addEventListener("clear", () => st.cleared());
      es.addEventListener("cast-devices", (e) => useCastStore.getState().setDevices(JSON.parse((e as MessageEvent).data) as CastDevice[]));
      es.addEventListener("cast-status", (e) => onCastStatus(JSON.parse((e as MessageEvent).data) as CastStatus));
    };
    connect();
    // A phone that was locked: the stream may have died without a word, and the device went on
    // meanwhile. Take over where it is before the user presses "next".
    let hiddenAt = document.visibilityState === "hidden" ? Date.now() : 0;
    const visible = () => {
      if (document.visibilityState === "hidden") {
        hiddenAt = Date.now();
        return;
      }
      const cast = useCastStore.getState();
      if (!cast.active || cast.active === BROWSER_DEVICE) return;
      loadCast();
      if (es && hiddenAt > 0 && Date.now() - hiddenAt > 60000) {
        es.close();
        connect();
      }
    };
    document.addEventListener("visibilitychange", visible);
    const unwatch = watchNowPlaying();
    return () => {
      document.removeEventListener("visibilitychange", visible);
      unwatch();
      alive = false;
      if (retry) clearTimeout(retry);
      es?.close();
      st.reset();
    };
  }, []);
}
