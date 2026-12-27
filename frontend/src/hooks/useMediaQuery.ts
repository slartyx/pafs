import { useSyncExternalStore } from "react";

export function useMediaQuery(query: string): boolean {
  return useSyncExternalStore(
    (cb) => {
      const m = matchMedia(query);
      m.addEventListener("change", cb);
      return () => m.removeEventListener("change", cb);
    },
    () => matchMedia(query).matches,
  );
}

/** < 768 px: phone layout */
export const useIsMobile = () => useMediaQuery("(max-width: 767px)");
/** >= 1024 px: desktop layout with sidebar */
export const useIsDesktop = () => useMediaQuery("(min-width: 1024px)");
/** touch-first device: always show row actions instead of hover */
export const useCoarse = () => useMediaQuery("(pointer: coarse)");
