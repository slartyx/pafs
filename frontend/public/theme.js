// Runs before first paint so the page never flashes in the wrong theme (external file: CSP has no inline scripts).
// Theme names and background colors: keep in sync with src/lib/themes.ts and src/index.css.
(function () {
  var bg = {
    "terminal-dark": "#0f1114",
    "oled-black": "#000000",
    "paper-light": "#f6f2e9",
    "nord-slate": "#2e3440",
    "phosphor-amber": "#0b0905",
    "tokyo-night": "#1a1b26",
    "gruvbox-dark": "#282828",
    "dracula-violet": "#1e1f29",
    "solarized-dark": "#002b36",
    "vinyl-crimson": "#141012",
    "synthwave": "#16101f",
    "phosphor-green": "#050a06",
    "espresso": "#1b1512",
    "solarized-light": "#fdf6e3",
    "snow-light": "#f4f6f8"
  };
  var light = { "paper-light": 1, "solarized-light": 1, "snow-light": 1 };
  var t = null;
  try { t = localStorage.getItem("pafs.theme"); } catch (e) {}
  // the two themes before the presets
  if (t === "dark") t = "terminal-dark";
  if (t === "light") t = "paper-light";
  if (!bg[t]) t = "terminal-dark";
  try { localStorage.setItem("pafs.theme", t); } catch (e) {}
  var root = document.documentElement;
  root.setAttribute("data-theme", t);
  root.style.colorScheme = light[t] ? "light" : "dark";
  var meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute("content", bg[t]);
})();
