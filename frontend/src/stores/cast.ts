import { create } from "zustand";
import type { CastDevice, CastStatus } from "../api/types";

/**
 * Cast devices and what they play (fed by GET /api/cast/devices and the cast-* live events).
 * active = the device this tab plays on; null = this device (the local player).
 */
interface CastState {
  enabled: boolean;
  /** this client is in the server's network: it sees the devices pafs found there */
  local: boolean;
  /** the Cast SDK of the browser is ready (Chrome): casting to the devices of the own network */
  browser: boolean;
  /** the device of the browser's own network this tab casts to (active = "browser") */
  browserDevice: CastDevice | null;
  devices: CastDevice[];
  sessions: Record<string, CastStatus>; // by device id
  active: string | null;
  pickerOpen: boolean;
  searching: boolean;

  setDevices(d: CastDevice[]): void;
  setStatus(st: CastStatus): void;
  setActive(id: string | null): void;
  openPicker(open: boolean): void;
}

export const useCastStore = create<CastState>()((set) => ({
  enabled: false,
  local: true,
  browser: false,
  browserDevice: null,
  devices: [],
  sessions: {},
  active: null,
  pickerOpen: false,
  searching: false,

  setDevices(devices) {
    set({ devices });
  },
  setStatus(st) {
    set((s) => {
      const sessions = { ...s.sessions };
      if (st.state === "ended") delete sessions[st.deviceId];
      else sessions[st.deviceId] = st;
      return { sessions };
    });
  },
  setActive(active) {
    set({ active });
  },
  openPicker(pickerOpen) {
    set({ pickerOpen });
  },
}));

/** id of the device of the browser's own network in active */
export const BROWSER_DEVICE = "browser";

export const castingTo = (): CastDevice | null => {
  const s = useCastStore.getState();
  if (!s.active) return null;
  if (s.active === BROWSER_DEVICE) return s.browserDevice;
  return s.devices.find((d) => d.id === s.active) ?? null;
};
