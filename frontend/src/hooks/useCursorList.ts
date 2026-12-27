import { useCallback, useEffect, useRef, useState } from "react";
import type { PageFetcher } from "../api/client";

export interface CursorList<T> {
  items: T[];
  /** total from the first page (exact or capped estimate); falls back to the loaded count */
  total: number;
  hasMore: boolean;
  loading: boolean;
  error: string | null;
  loadMore(): void;
  reload(): void;
}

type ListState<T> = { key: string | null; items: T[]; next: string | null; total: number; done: boolean; loading: boolean; error: string | null };

// lists seen lately, so going back to a list shows it at once with everything loaded before (its
// scroll position is kept by VirtualList)
const CACHE_TTL = 10 * 60 * 1000;
const CACHE_MAX = 30;
const cache = new Map<string, { state: ListState<unknown>; at: number }>();

function cached<T>(key: string): ListState<T> | null {
  const c = cache.get(key);
  if (!c || Date.now() - c.at > CACHE_TTL) return null;
  return c.state as ListState<T>;
}

function remember(state: ListState<unknown>) {
  if (state.key === null || state.loading || state.error || !state.items.length) return;
  cache.delete(state.key);
  cache.set(state.key, { state, at: Date.now() });
  while (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value!);
}

/**
 * Loads a keyset-paginated list page by page. `key` identifies the list; when it changes the
 * list resets and the in-flight request is aborted.
 */
export function useCursorList<T>(key: string | null, fetcher: PageFetcher<T> | null): CursorList<T> {
  const [state, setState] = useState<ListState<T>>(() => (key !== null && cached<T>(key)) || { key: null, items: [], next: null, total: 0, done: false, loading: false, error: null });
  const inflight = useRef<AbortController | null>(null);
  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;
  const [gen, setGen] = useState(0);
  const reloaded = useRef(0);

  const fetchPage = useCallback((cursor: string | null, forKey: string) => {
    const f = fetcherRef.current;
    if (!f) return;
    inflight.current?.abort();
    const ctl = new AbortController();
    inflight.current = ctl;
    setState((s) => ({ ...s, loading: true, error: null }));
    f(cursor, ctl.signal)
      .then((p) => {
        if (ctl.signal.aborted) return;
        setState((s) => {
          if (s.key !== forKey) return s;
          const items = cursor ? s.items.concat(p.items) : p.items;
          return {
            ...s,
            items,
            next: p.next,
            done: !p.next,
            total: p.total !== undefined && !cursor ? p.total : Math.max(s.total, items.length),
            loading: false,
          };
        });
      })
      .catch((e: Error) => {
        if (ctl.signal.aborted) return;
        setState((s) => (s.key === forKey ? { ...s, loading: false, error: e.message } : s));
      });
  }, []);

  useEffect(() => {
    inflight.current?.abort();
    if (key === null) {
      setState({ key: null, items: [], next: null, total: 0, done: true, loading: false, error: null });
      return;
    }
    const c = gen === reloaded.current ? cached<T>(key) : null; // reload() always asks again
    reloaded.current = gen;
    if (c) {
      setState(c);
      return;
    }
    setState({ key, items: [], next: null, total: 0, done: false, loading: true, error: null });
    fetchPage(null, key);
    return () => inflight.current?.abort();
  }, [key, gen, fetchPage]);

  useEffect(() => remember(state as ListState<unknown>), [state]);

  const stateRef = useRef(state);
  stateRef.current = state;
  const loadMore = useCallback(() => {
    const s = stateRef.current;
    if (s.loading || s.done || !s.next || s.key === null) return;
    stateRef.current = { ...s, loading: true }; // no second request before the re-render
    fetchPage(s.next, s.key);
  }, [fetchPage]);

  const reload = useCallback(() => setGen((g) => g + 1), []);

  // the total can be a capped estimate (10000+): never show fewer rows than loaded
  const total = state.done ? state.items.length : Math.max(state.total, state.items.length);
  return { items: state.items, total, hasMore: !state.done, loading: state.loading, error: state.error, loadMore, reload };
}
