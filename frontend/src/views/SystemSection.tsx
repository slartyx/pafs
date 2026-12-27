import { useEffect, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { LibraryStats, SystemInfo } from "../api/types";
import { Spinner } from "../components/ui";
import { ago, bytes, number, span } from "../lib/format";

const size = (n: number) => bytes(n).toLowerCase();

function Row({ k, children }: { k: string; children: ReactNode }) {
  return (
    <div className="flex gap-4 py-0.5">
      <dt className="w-36 shrink-0 text-muted">{k}</dt>
      <dd className="min-w-0 break-all">{children}</dd>
    </div>
  );
}

function LibraryRow({ l, total = false }: { l: LibraryStats; total?: boolean }) {
  return (
    <tr className={`border-t border-line ${total ? "font-semibold" : ""}`}>
      <td className="max-w-40 truncate py-1 pr-3 font-sans" title={l.name}>{l.name}</td>
      <td className="py-1 pr-3 text-muted">{l.kind === "audiobook" ? "audiobooks" : l.kind}</td>
      <td className="py-1 pr-3 text-right">{number(l.dirs)}</td>
      <td className="py-1 pr-3 text-right">{number(l.releases)}</td>
      <td className="py-1 pr-3 text-right">{number(l.tracks)}</td>
      <td className="py-1 pr-3 text-right whitespace-nowrap">{span(l.durationMs)}</td>
      <td className="py-1 text-right whitespace-nowrap">{size(l.sizeBytes)}</td>
    </tr>
  );
}

/** settings > system & statistics: a plain key/value listing (server internals for admins only). */
export function SystemSection() {
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    api.system().then(setInfo, (e: Error) => setErr(e.message));
  }, []);
  if (err) return <p className="text-sm text-red-500">{err}</p>;
  if (!info) return <Spinner />;
  const t = info.totals;
  const sys = info.system;
  return (
    <div className="grid gap-4 font-mono text-xs">
      <dl>
        <Row k="version">{/^\d/.test(info.version) ? `v${info.version}` : info.version}</Row>
        {sys && <Row k="uptime">{span(sys.uptimeSec * 1000)}</Row>}
        {sys && <Row k="transcoder">{sys.transcoder ? `available (${sys.transcoder})` : "not available"}</Row>}
        <Row k="source">
          <a href={info.source} target="_blank" rel="noreferrer" className="text-accent hover:underline">
            {info.source.replace(/^https?:\/\//, "")}
          </a>
        </Row>
      </dl>
      <dl>
        <Row k="libraries">{number(t.id)}</Row>
        <Row k="dirs / releases">
          {number(t.dirs)} / {number(t.releases)}
        </Row>
        <Row k="tracks">{number(t.tracks)}</Row>
        <Row k="total playtime">{span(t.durationMs)}</Row>
        <Row k="storage size">
          {size(t.sizeBytes)}
          {sys && <span className="text-muted"> · database {size(sys.dbSizeBytes)}</span>}
        </Row>
        {sys && <Row k="last scan">{sys.lastScan ? ago(sys.lastScan) : "never"}</Row>}
      </dl>
      {info.libraries.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full tabular-nums">
            <thead className="text-left text-muted">
              <tr>
                <th className="py-1 pr-3 font-normal">library</th>
                <th className="py-1 pr-3 font-normal">kind</th>
                <th className="py-1 pr-3 text-right font-normal">dirs</th>
                <th className="py-1 pr-3 text-right font-normal">releases</th>
                <th className="py-1 pr-3 text-right font-normal">tracks</th>
                <th className="py-1 pr-3 text-right font-normal">playtime</th>
                <th className="py-1 text-right font-normal">size</th>
              </tr>
            </thead>
            <tbody>
              {info.libraries.map((l) => (
                <LibraryRow key={l.id} l={l} />
              ))}
              {info.libraries.length > 1 && <LibraryRow l={{ ...t, name: "total", kind: "" }} total />}
            </tbody>
          </table>
        </div>
      )}
      {t.updatedAt && <p className="text-muted">counted {ago(t.updatedAt)}, after every scan</p>}
    </div>
  );
}
