import { Cast, Check, Layers, Loader2, MonitorSmartphone, Speaker, Tv, X } from "lucide-react";
import type { ReactNode } from "react";
import type { CastDevice } from "../../api/types";
import { castStop, castTo, castToBrowser, openCastPicker } from "../../player/cast";
import { useAppStore } from "../../stores/app";
import { BROWSER_DEVICE, useCastStore } from "../../stores/cast";
import { IconButton } from "../ui";

function DeviceIcon({ d, size = 20 }: { d: CastDevice; size?: number }) {
  if (d.kind === "cast-group") return <Layers size={size} />;
  if (/tv|chromecast|shield|bravia|android|kodi|samsung|lg|philips|panasonic/i.test(`${d.model ?? ""} ${d.name}`)) return <Tv size={size} />;
  return <Speaker size={size} />;
}

/** second line in the picker: group, model, and "dlna" for UPnP renderers (Kodi, HEOS, TVs) */
function deviceInfo(d: CastDevice): string | undefined {
  if (d.kind === "cast-group") return "speaker group";
  const model = d.model?.toLowerCase();
  if (d.kind === "upnp") return model ? `${model} · dlna` : "dlna";
  return model;
}

/** Name of the device that plays, or null. */
export function useCastDevice(): CastDevice | null {
  const active = useCastStore((s) => s.active);
  const dev = useCastStore((s) => (s.active === BROWSER_DEVICE ? s.browserDevice : s.devices.find((d) => d.id === s.active)));
  if (!active) return null;
  return dev ?? { id: active, name: "device", kind: "cast" };
}

/**
 * Opens the device picker; highlighted while a device plays. Hidden when casting is off, and outside
 * the server's network when the browser cannot cast itself (no Chrome).
 */
export function CastButton({ className = "", size = 18 }: { className?: string; size?: number }) {
  const enabled = useCastStore((s) => s.enabled && (s.local || s.browser));
  const dev = useCastDevice();
  if (!enabled) return null;
  return (
    <IconButton
      label={dev ? `playing on ${dev.name}` : "play on…"}
      active={!!dev}
      className={className}
      onClick={(e) => {
        e.stopPropagation();
        openCastPicker();
      }}
    >
      <Cast size={size} />
    </IconButton>
  );
}

/** "on wohnzimmer" under the track while a device plays. */
export function CastLabel({ className = "" }: { className?: string }) {
  const dev = useCastDevice();
  const connecting = useCastStore((s) => !!(s.active && s.sessions[s.active]?.connecting));
  if (!dev) return null;
  return (
    <span className={`inline-flex min-w-0 items-center gap-1 text-accent ${className}`}>
      <Cast size={12} className="shrink-0" />
      <span className="truncate">{connecting ? `connecting to ${dev.name}…` : `on ${dev.name}`}</span>
    </span>
  );
}

function Row({ icon, label, sub, active, onClick }: { icon: ReactNode; label: string; sub?: string; active: boolean; onClick(): void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`flex h-14 w-full items-center gap-4 rounded-lg px-3 text-left active:bg-elev hover:bg-elev ${active ? "text-accent" : ""}`}
    >
      <span className={active ? "text-accent" : "text-muted"}>{icon}</span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[15px]">{label}</span>
        {sub && <span className="block truncate text-xs text-muted">{sub}</span>}
      </span>
      {active && <Check size={18} />}
    </button>
  );
}

/** Bottom sheet: this device or one of the cast devices in the network. */
export function CastPicker() {
  const open = useCastStore((s) => s.pickerOpen);
  const devices = useCastStore((s) => s.devices);
  const sessions = useCastStore((s) => s.sessions);
  const active = useCastStore((s) => s.active);
  const searching = useCastStore((s) => s.searching);
  const local = useCastStore((s) => s.local);
  const browserDevice = useCastStore((s) => s.browserDevice);
  const me = useAppStore((s) => s.user?.id);
  if (!open) return null;
  const close = () => useCastStore.getState().openPicker(false);
  const pick = (fn: () => Promise<void>) => () => {
    close();
    fn();
  };
  return (
    <div className="fixed inset-0 z-[60] flex flex-col justify-end bg-black/50" onClick={close} role="dialog" aria-label="play on">
      <div className="mx-auto w-full max-w-lg rounded-t-2xl border-t border-line bg-panel pb-safe" onClick={(e) => e.stopPropagation()}>
        <div className="mx-auto mt-2 h-1 w-10 rounded-full bg-line" />
        <div className="flex items-center gap-2 px-4 pb-1 pt-3">
          <div className="flex-1 text-[15px] font-semibold">play on</div>
          {searching && <Loader2 size={16} className="animate-spin text-muted" aria-label="searching…" />}
          <button type="button" aria-label="close" onClick={close} className="rounded-full p-1 text-muted">
            <X size={18} />
          </button>
        </div>
        <div className="max-h-[60vh] overflow-y-auto px-2 pb-3">
          <Row icon={<MonitorSmartphone size={20} />} label="this device" active={!active} onClick={pick(castStop)} />
          {!local && (
            // outside the server's network: Chrome finds the devices of the own network
            <Row
              icon={<Cast size={20} />}
              label={active === BROWSER_DEVICE && browserDevice ? browserDevice.name : "cast device…"}
              sub={active === BROWSER_DEVICE ? "in your network" : "pick one in your network"}
              active={active === BROWSER_DEVICE}
              onClick={pick(castToBrowser)}
            />
          )}
          {local && devices.map((d) => {
            const st = sessions[d.id];
            const sub = st && st.userId !== me ? `playing for ${st.username}` : deviceInfo(d);
            return <Row key={d.id} icon={<DeviceIcon d={d} />} label={d.name} sub={sub} active={active === d.id} onClick={pick(() => castTo(d))} />;
          })}
          {local && !devices.length && (
            <div className="px-3 py-4 text-sm text-muted">{searching ? "searching…" : "no devices found"}</div>
          )}
        </div>
      </div>
    </div>
  );
}
