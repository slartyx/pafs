/** The theme presets. Colors here only feed the picker preview and the browser bar; the page itself
 * takes them from index.css (keep both, and public/theme.js, in sync). */
export const THEMES = [
  { name: "terminal-dark", dark: true, bg: "#0f1114", panel: "#15181c", text: "#e6e9ed", accent: "#34d399" },
  { name: "oled-black", dark: true, bg: "#000000", panel: "#0a0a0a", text: "#ececec", accent: "#34d399" },
  { name: "paper-light", dark: false, bg: "#f6f2e9", panel: "#fbf9f3", text: "#1c1a16", accent: "#0b6148" },
  { name: "nord-slate", dark: true, bg: "#2e3440", panel: "#353c4a", text: "#eceff4", accent: "#88c0d0" },
  { name: "phosphor-amber", dark: true, bg: "#0b0905", panel: "#12100a", text: "#ffb33c", accent: "#ffb000" },
  { name: "phosphor-green", dark: true, bg: "#050a06", panel: "#0a120c", text: "#4dff88", accent: "#39ff6a" },
  { name: "tokyo-night", dark: true, bg: "#1a1b26", panel: "#1f2335", text: "#c0caf5", accent: "#7aa2f7" },
  { name: "gruvbox-dark", dark: true, bg: "#282828", panel: "#32302f", text: "#ebdbb2", accent: "#fabd2f" },
  { name: "dracula-violet", dark: true, bg: "#1e1f29", panel: "#282a36", text: "#f8f8f2", accent: "#bd93f9" },
  { name: "solarized-dark", dark: true, bg: "#002b36", panel: "#073642", text: "#eee8d5", accent: "#2aa198" },
  { name: "vinyl-crimson", dark: true, bg: "#141012", panel: "#1c1619", text: "#efe6e8", accent: "#f43f5e" },
  { name: "synthwave", dark: true, bg: "#16101f", panel: "#1e1629", text: "#f1e9ff", accent: "#ff5fd2" },
  { name: "espresso", dark: true, bg: "#1b1512", panel: "#231b17", text: "#efe3d6", accent: "#e0a370" },
  { name: "solarized-light", dark: false, bg: "#fdf6e3", panel: "#fffbef", text: "#073642", accent: "#1f6fae" },
  { name: "snow-light", dark: false, bg: "#f4f6f8", panel: "#ffffff", text: "#14181d", accent: "#2563eb" },
] as const;

export type ThemeName = (typeof THEMES)[number]["name"];

export const LIGHT_THEME: ThemeName = "paper-light";
export const DEFAULT_THEME: ThemeName = "terminal-dark";

export const themeInfo = (name: string) => THEMES.find((t) => t.name === name);
export const isTheme = (name: unknown): name is ThemeName => typeof name === "string" && !!themeInfo(name);
export const isDark = (name: ThemeName) => themeInfo(name)?.dark ?? true;

function write(key: string, v: string) {
  try {
    localStorage.setItem(key, v);
  } catch {
    /* blocked */
  }
}

/** The theme in use: what theme.js put on <html> before the first paint. */
export function currentTheme(): ThemeName {
  const t = document.documentElement.dataset.theme;
  return isTheme(t) ? t : DEFAULT_THEME;
}

/** The dark theme the quick switch goes back to. */
export function lastDarkTheme(): ThemeName {
  try {
    const t = localStorage.getItem("pafs.darkTheme");
    if (isTheme(t) && isDark(t)) return t;
  } catch {
    /* blocked */
  }
  return DEFAULT_THEME;
}

/** Shows a theme and remembers it in this browser (pafs.theme, and pafs.darkTheme for dark ones). */
export function applyTheme(name: ThemeName) {
  const root = document.documentElement;
  root.dataset.theme = name;
  root.style.colorScheme = isDark(name) ? "dark" : "light";
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", themeInfo(name)?.bg ?? "#0f1114");
  write("pafs.theme", name);
  if (isDark(name)) write("pafs.darkTheme", name);
}
