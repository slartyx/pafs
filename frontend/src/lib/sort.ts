import { useState } from "react";
import type { Folder, Track } from "../api/types";

// Every list sorts a–z or by the date of the dir (newest first); some also have an order of their
// own (when favorited, ranked, played, …). The choice is kept per kind of list in this browser.

export type SortOption<T extends string = string> = [T, string];

export const AZ: SortOption<"name"> = ["name", "a–z"];
export const DATE: SortOption<"date"> = ["date", "date"];

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

/** The sort of a kind of list ("search", "releases", …); the first option is the default. */
export function useListSort<T extends string>(kind: string, options: SortOption<T>[]): [T, (v: T) => void] {
  const key = `pafs.sort.${kind}`;
  const [value, setValue] = useState<T>(() => {
    const v = read(key);
    return options.some(([o]) => o === v) ? (v as T) : options[0][0];
  });
  const set = (v: T) => {
    setValue(v);
    try {
      localStorage.setItem(key, v);
    } catch {
      /* blocked */
    }
  };
  return [value, set];
}

const collator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

/** A fixed list sorted a–z or newest dir first; any other order keeps the list as it is. */
export function sortFolders(items: Folder[], sort: string): Folder[] {
  if (sort === "name") return items.slice().sort((a, b) => collator.compare(a.name, b.name));
  if (sort === "date") return items.slice().sort((a, b) => b.mtime.localeCompare(a.mtime));
  return items;
}

export function sortTracks(items: Track[], sort: string): Track[] {
  if (sort === "name") return items.slice().sort((a, b) => collator.compare(`${a.artist ?? ""} ${a.title}`, `${b.artist ?? ""} ${b.title}`));
  // newest dir first, a release's tracks together in album order
  if (sort === "date")
    return items.slice().sort((a, b) => b.date.localeCompare(a.date) || a.release.localeCompare(b.release) || collator.compare(a.filename, b.filename));
  return items;
}
