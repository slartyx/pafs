import { Check, CircleCheck, CircleX, Info, RotateCcw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { ServerSetting } from "../api/types";
import { IconButton, Spinner } from "../components/ui";
import { useAppStore } from "../stores/app";

/**
 * settings > server (admins): every server setting with where its value comes from. The ones that
 * work without a restart can be changed here (kept in the database, they win over the PAFS_*
 * variable); the others are shown only.
 */
export function ServerSection() {
  const [list, setList] = useState<ServerSetting[] | null>(null);
  const notify = useAppStore((s) => s.notify);
  const load = () => api.serverSettings().then((r) => setList(r.settings), (e: Error) => notify(e.message));
  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  if (!list) return <Spinner />;
  const groups = [...new Set(list.map((s) => s.group))];
  return (
    <div className="grid gap-4">
      <p className="text-xs text-muted">
        changes apply at once (or with the next scan / ai run) and win over the <span className="font-mono">PAFS_*</span> variables; the rest is read when the server starts.
      </p>
      {groups.map((g) => (
        <div key={g}>
          <div className="mb-1 text-xs font-semibold uppercase tracking-wide text-muted">{g}</div>
          <ul className="divide-y divide-line">
            {list
              .filter((s) => s.group === g)
              .map((s) => (
                <SettingRow key={s.key} s={s} onChanged={load} />
              ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

function SettingRow({ s, onChanged }: { s: ServerSetting; onChanged(): void }) {
  const notify = useAppStore((st) => st.notify);
  const [value, setValue] = useState(s.secret ? "" : s.value);
  const [busy, setBusy] = useState(false);
  const [help, setHelp] = useState(false); // the long help, opened by a click on (i)
  const info = useRef<HTMLButtonElement>(null);
  // open: a click anywhere closes it (on (i) itself its own click toggles)
  useEffect(() => {
    if (!help) return;
    const close = (e: PointerEvent) => {
      if (!info.current?.contains(e.target as Node)) setHelp(false);
    };
    document.addEventListener("pointerdown", close, true);
    return () => document.removeEventListener("pointerdown", close, true);
  }, [help]);
  const [tested, setTested] = useState<{ ok: boolean; message: string } | "testing" | null>(null);
  useEffect(() => setValue(s.secret ? "" : s.value), [s.value, s.secret]);
  const test = async () => {
    setTested("testing");
    try {
      setTested(await api.testServerSetting(s.key, value));
    } catch (e) {
      setTested({ ok: false, message: (e as Error).message });
    }
  };
  const save = async (v: string) => {
    setBusy(true);
    try {
      await api.setServerSetting(s.key, v);
      notify(`${s.key.toLowerCase()} saved`);
      onChanged();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const reset = async () => {
    setBusy(true);
    try {
      await api.resetServerSetting(s.key);
      notify(`${s.key.toLowerCase()} reset`);
      onChanged();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const changed = s.secret ? value !== "" : value !== s.value;
  const source = s.source === "ui" ? "set here" : s.source === "env" ? "env" : "default";
  return (
    <li className="relative grid gap-1 py-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,16rem)] sm:items-center sm:gap-3">
      <div className="min-w-0">
        <div className="flex flex-wrap items-baseline gap-x-2 font-mono text-[12px]">
          <span className="break-all">{s.key.toLowerCase()}</span>
          <button
            type="button"
            aria-label="explain"
            aria-expanded={help}
            ref={info}
            onClick={() => setHelp(!help)}
            className="self-center text-muted hover:text-accent"
          >
            <Info size={13} />
          </button>
          <span className={`text-[10px] ${s.source === "ui" ? "text-accent" : "text-muted"}`}>{source}</span>
          {s.live && s.live !== "now" && <span className="text-[10px] text-muted">· {s.live}</span>}
        </div>
        <div className="text-xs text-muted">{s.help}</div>
        {/* the long help: opened by a click on (i), closed by the next click anywhere */}
        <div
          role="tooltip"
          className={`${help ? "block" : "hidden"} absolute left-0 right-0 top-full z-20 mt-0.5 rounded-md border border-line bg-elev p-3 text-xs leading-relaxed text-fg shadow-lg`}
        >
          {s.details || s.help}
          <div className="mt-1 font-mono text-[10px] text-muted">
            PAFS_{s.key} · {s.live === "now" ? "applies at once" : s.live ? `applies from the ${s.live}` : "environment only, read at start"}
          </div>
        </div>
      </div>
      {!s.live ? (
        <div className="break-all font-mono text-xs text-muted" title="environment only, read at start">
          {s.secret && s.key !== "DATABASE_URL" ? (s.value ? "set" : "–") : s.value || "–"}
        </div>
      ) : s.kind === "bool" ? (
        <label className="inline-flex items-center gap-2 text-sm">
          <input type="checkbox" checked={s.value === "true"} disabled={busy} onChange={(e) => save(String(e.target.checked))} />
          {s.value === "true" ? "on" : "off"}
          {s.source === "ui" && (
            <IconButton label="reset to env / default" className="size-8" onClick={reset} disabled={busy}>
              <RotateCcw size={14} />
            </IconButton>
          )}
        </label>
      ) : (
        <form
          className="flex items-center gap-1"
          onSubmit={(e) => {
            e.preventDefault();
            if (changed || s.secret) save(value);
          }}
        >
          <input
            className="h-9 w-full min-w-0 rounded-md border border-line bg-bg px-2 font-mono text-xs outline-none focus:border-accent"
            type={s.secret ? "password" : "text"}
            value={value}
            placeholder={s.secret ? (s.value ? "set – type to replace, save empty to clear" : "not set") : ""}
            autoComplete="off"
            onChange={(e) => setValue(e.target.value)}
            disabled={busy}
          />
          <IconButton label="save" type="submit" className="size-8" disabled={busy || !(changed || s.secret)}>
            {busy ? <Spinner className="size-4" /> : <Check size={15} />}
          </IconButton>
          {s.test && (
            <button
              type="button"
              onClick={test}
              disabled={busy || tested === "testing"}
              className="h-8 shrink-0 rounded-md border border-line px-2 text-xs hover:border-accent disabled:opacity-50"
              title={value ? "test the typed key" : "test the key in use"}
            >
              {tested === "testing" ? <Spinner className="size-3.5" /> : "test"}
            </button>
          )}
          {s.source === "ui" && (
            <IconButton label="reset to env / default" className="size-8" onClick={reset} disabled={busy}>
              <RotateCcw size={14} />
            </IconButton>
          )}
        </form>
      )}
      {tested && tested !== "testing" && (
        <div className={`flex items-start gap-1.5 text-xs sm:col-span-2 ${tested.ok ? "text-accent" : "text-red-500"}`}>
          {tested.ok ? <CircleCheck size={14} className="mt-px shrink-0" /> : <CircleX size={14} className="mt-px shrink-0" />}
          <span className="break-words font-mono">{tested.message}</span>
        </div>
      )}
    </li>
  );
}
