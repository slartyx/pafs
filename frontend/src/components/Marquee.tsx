import { useLayoutEffect, useRef, type ReactNode } from "react";

const HOLD = 3000; // ms standing still at the start and at the end
const SPEED = 40; // px per second

/**
 * One line that scrolls when it does not fit: it stands for 3 s, scrolls to its last character,
 * stands for 3 s, jumps back to the start, and again. Fits it, it just stands.
 */
export function Marquee({ children, className = "" }: { children: ReactNode; className?: string }) {
  const box = useRef<HTMLSpanElement>(null);
  const inner = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const b = box.current;
    const el = inner.current;
    if (!b || !el) return;
    let anim: Animation | null = null;
    const start = () => {
      anim?.cancel();
      anim = null;
      const over = el.scrollWidth - b.clientWidth;
      if (over <= 1 || !el.animate) return;
      const move = (over / SPEED) * 1000;
      const total = HOLD + move + HOLD;
      anim = el.animate(
        [
          { transform: "translateX(0)", offset: 0 },
          { transform: "translateX(0)", offset: HOLD / total },
          { transform: `translateX(${-over}px)`, offset: (HOLD + move) / total },
          { transform: `translateX(${-over}px)`, offset: 1 },
        ],
        { duration: total, iterations: Infinity, easing: "linear" },
      );
    };
    start();
    const ro = new ResizeObserver(start);
    ro.observe(b);
    ro.observe(el);
    return () => {
      ro.disconnect();
      anim?.cancel();
    };
  }, [children]);
  return (
    <span ref={box} className={`block min-w-0 overflow-hidden whitespace-nowrap ${className}`}>
      <span ref={inner} className="inline-block">
        {children}
      </span>
    </span>
  );
}
