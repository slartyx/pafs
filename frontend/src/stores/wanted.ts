import { create } from "zustand";
import { api } from "../api/client";

/** Found entries of the wanted list not seen yet, for the badge in the sidebar. */
export const useWantedNew = create<{ n: number; refresh(): void }>((set) => ({
  n: 0,
  refresh: () => api.wantedCount().then((c) => set({ n: c.new }), () => {}),
}));
