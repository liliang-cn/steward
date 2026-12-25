import { load, store } from "@/lib/store";

export type Theme = "dark" | "light";

const KEY = "oss_theme";

// savedTheme is the reader's choice, or the system's until they make one.
export function savedTheme(): Theme {
  const saved = load(KEY);
  if (saved === "dark" || saved === "light") return saved;
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

export function applyTheme(theme: Theme) {
  document.documentElement.classList.toggle("dark", theme === "dark");
}

export function saveTheme(theme: Theme) {
  store(KEY, theme);
  applyTheme(theme);
}
