import { useVirtualizer } from "@tanstack/react-virtual";
import { forwardRef, useEffect, useImperativeHandle, useLayoutEffect, useRef, type ReactNode } from "react";

export interface VirtualListHandle {
  scrollToIndex(i: number, align?: "auto" | "start"): void;
}

interface Props {
  count: number;
  rowHeight: number;
  renderRow(index: number): ReactNode;
  /** called with the last rendered index; the caller decides whether to load the next page */
  onRangeEnd?(lastIndex: number): void;
  onScrollTop?(scrollTop: number): void;
  header?: ReactNode;
  headerHeight?: number;
  className?: string;
  overscan?: number;
  getKey?(index: number): string | number;
  /** remembers the scroll position under this key: the list opens there again (back from a release) */
  scrollKey?: string;
}

const positions = new Map<string, number>();

/**
 * Windowed list with a fixed row height (no measuring = smooth 60 fps on phones). Rows are
 * absolutely positioned with translateY; only the visible rows plus overscan are in the DOM.
 * An optional header scrolls with the list.
 */
export const VirtualList = forwardRef<VirtualListHandle, Props>(function VirtualList(
  { count, rowHeight, renderRow, onRangeEnd, onScrollTop, header, headerHeight = 0, className = "", overscan = 12, getKey, scrollKey },
  ref,
) {
  const parent = useRef<HTMLDivElement>(null);
  const v = useVirtualizer({
    count,
    getScrollElement: () => parent.current,
    estimateSize: () => rowHeight,
    overscan,
    paddingStart: headerHeight,
    scrollPaddingStart: headerHeight,
    getItemKey: getKey,
  });

  useEffect(() => {
    v.measure();
  }, [rowHeight, headerHeight, v]);

  // back at a list: the position it had, once its rows are there (once per key)
  const restored = useRef<string | null>(null);
  const restoring = useRef(0); // until then the layout may still grow: keep setting the old position
  useLayoutEffect(() => {
    const el = parent.current;
    if (!el || !scrollKey || restored.current === scrollKey || count === 0) return;
    restored.current = scrollKey;
    const top = positions.get(scrollKey);
    if (!top) return;
    restoring.current = performance.now() + 600;
    const stop = () => (restoring.current = 0); // the user scrolls: leave it to them
    for (const t of ["wheel", "touchstart", "keydown", "pointerdown"]) el.addEventListener(t, stop, { once: true, passive: true });
    const apply = () => {
      if (Math.abs(el.scrollTop - top) > 1) el.scrollTop = top;
      if (performance.now() < restoring.current) requestAnimationFrame(apply);
    };
    apply();
  }, [scrollKey, count]);

  useImperativeHandle(ref, () => ({ scrollToIndex: (i, align = "auto") => v.scrollToIndex(i, { align }) }), [v]);

  const items = v.getVirtualItems();
  const last = items.length ? items[items.length - 1].index : -1;
  useEffect(() => {
    if (onRangeEnd && last >= 0) onRangeEnd(last);
  }, [last, count, onRangeEnd]);

  return (
    <div
      ref={parent}
      className={`overflow-x-hidden overflow-y-auto overscroll-contain [contain:strict] ${className}`}
      onScroll={
        scrollKey || onScrollTop
          ? (e) => {
              const top = e.currentTarget.scrollTop;
              if (scrollKey && performance.now() >= restoring.current) positions.set(scrollKey, top);
              onScrollTop?.(top);
            }
          : undefined
      }
    >
      <div style={{ height: v.getTotalSize(), position: "relative", width: "100%" }}>
        {header && <div style={{ position: "absolute", top: 0, left: 0, right: 0, height: headerHeight }}>{header}</div>}
        {items.map((it) => (
          <div
            key={it.key}
            className="overflow-hidden"
            style={{ position: "absolute", top: 0, left: 0, right: 0, height: rowHeight, transform: `translateY(${it.start}px)` }}
          >
            {renderRow(it.index)}
          </div>
        ))}
      </div>
    </div>
  );
});
