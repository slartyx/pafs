import { useEffect, useRef } from "react";
import type { VirtualListHandle } from "../components/VirtualList";
import { playerControls } from "../player/useAudioController";

interface Options {
  count: number;
  selected: number;
  setSelected(i: number): void;
  list: React.RefObject<VirtualListHandle | null>;
  onEnter?(i: number): void;
  onBack?(): void;
  onKey?(key: string, i: number): boolean; // return true when handled
  pageSize?: number;
}

function typing(e: KeyboardEvent) {
  const t = e.target as HTMLElement | null;
  return !!t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || t.isContentEditable);
}

/**
 * Commander keys for the active list: ↑/↓, PgUp/PgDn, Home/End move the selection; Enter opens
 * or plays; Backspace goes up; Space toggles play/pause; other keys go to onKey (a, f, ...).
 */
export function useListKeys(o: Options) {
  const ref = useRef(o);
  ref.current = o;
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (typing(e) || e.altKey || e.ctrlKey || e.metaKey) return;
      const { count, selected, setSelected, list, onEnter, onBack, onKey, pageSize = 12 } = ref.current;
      const move = (i: number) => {
        const n = Math.max(0, Math.min(count - 1, i));
        setSelected(n);
        list.current?.scrollToIndex(n);
      };
      switch (e.key) {
        case "ArrowDown":
          move(selected < 0 ? 0 : selected + 1);
          break;
        case "ArrowUp":
          move(selected - 1);
          break;
        case "PageDown":
          move(selected + pageSize);
          break;
        case "PageUp":
          move(selected - pageSize);
          break;
        case "Home":
          move(0);
          break;
        case "End":
          move(count - 1);
          break;
        case "Enter":
          if (selected >= 0 && onEnter) onEnter(selected);
          else return;
          break;
        case "Backspace":
          if (onBack) onBack();
          else return;
          break;
        case " ":
          playerControls.togglePlay();
          break;
        default:
          if (!onKey || !onKey(e.key, selected)) return;
      }
      e.preventDefault();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);
}
