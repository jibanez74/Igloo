// The anti-flash script in index.html duplicates the storage key and canvas
// hexes, generated from theme-tokens.ts by `bun run generate:theme`.

import { MOTION_DURATION_STANDARD_MS } from "./constants";
import { getPrefersReducedMotion } from "./motion";
import { THEME_STORAGE_KEY } from "./theme-tokens";

type Theme = "light" | "dark";

export { THEME_STORAGE_KEY };

export const THEME_SWITCH_CLASS = "theme-switching";

// Literals, so THEME_TOKENS stays out of the bundle; theme-drift.test.ts pins
// them.
export const THEME_COLORS: Record<Theme, string> = {
  dark: "#0A1322",
  light: "#F2F7FC",
};

export function getStoredTheme(): Theme {
  try {
    return localStorage.getItem(THEME_STORAGE_KEY) === "light"
      ? "light"
      : "dark";
  } catch {
    return "dark";
  }
}

let activeTheme = getStoredTheme();

export function getActiveTheme(): Theme {
  return activeTheme;
}

type ThemeListener = () => void;

const listeners = new Set<ThemeListener>();

export function subscribeTheme(listener: ThemeListener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function applyTheme(theme: Theme): void {
  document.documentElement.classList.toggle("dark", theme === "dark");
  const meta = document.querySelector('meta[name="theme-color"]');
  meta?.setAttribute("content", THEME_COLORS[theme]);
  activeTheme = theme;
  for (const listener of listeners) {
    listener();
  }
}

let themeSwitchTimeoutId: number | undefined;

// Boot (AppBoot, the anti-flash script) must switch instantly.
function beginThemeSwitchTransition(): void {
  if (getPrefersReducedMotion()) {
    return;
  }

  document.documentElement.classList.add(THEME_SWITCH_CLASS);
  window.clearTimeout(themeSwitchTimeoutId);
  themeSwitchTimeoutId = window.setTimeout(() => {
    document.documentElement.classList.remove(THEME_SWITCH_CLASS);
    themeSwitchTimeoutId = undefined;
  }, MOTION_DURATION_STANDARD_MS);
}

export function setTheme(theme: Theme): void {
  try {
    localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    // Ignore storage failures (private mode, quota); still apply for this session.
  }
  beginThemeSwitchTransition();
  applyTheme(theme);
}
