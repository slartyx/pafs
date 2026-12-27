import { api } from "../api/client";
import type { User } from "../api/types";
import { useAppStore } from "../stores/app";

/** Downloads are for admins and the users the admin allowed. */
export const mayDownload = (u: User | null) => !!u && (u.isAdmin || u.canDownload);

/**
 * Starts a download in the browser: first asks the server whether it may start now (permission,
 * ban, limits, another download running), so a refusal shows as a message, not as a file.
 */
export async function startDownload(kind: "track" | "release", id: number) {
  const notify = useAppStore.getState().notify;
  try {
    await api.downloadCheck(kind);
  } catch (e) {
    notify((e as Error).message);
    return;
  }
  const a = document.createElement("a");
  a.href = kind === "track" ? `/api/tracks/${id}/download` : `/api/folders/${id}/download`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
  notify(kind === "track" ? "download started" : "zip download started");
}
