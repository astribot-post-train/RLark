import { useEffect, useState } from "react";

export type ThemePreference = "light" | "dark" | "system";
export type ResolvedTheme = "light" | "dark";

export const THEME_PREF_KEY = "astriguard-theme";
export const LEGACY_THEME_KEY = "rlark-theme";

function normalizePreference(raw: string | null): ThemePreference | null {
  if (!raw) return null;
  let value = raw.trim();
  if (value.startsWith('"') && value.endsWith('"')) {
    try {
      value = String(JSON.parse(value));
    } catch {
      value = value.slice(1, -1);
    }
  }
  if (value === "light" || value === "dark" || value === "system") {
    return value;
  }
  return null;
}

export function readThemePreference(
  storage: Pick<Storage, "getItem"> | undefined =
    typeof localStorage !== "undefined" ? localStorage : undefined,
): ThemePreference {
  if (!storage) return "light";
  try {
    return (
      normalizePreference(storage.getItem(THEME_PREF_KEY)) ??
      normalizePreference(storage.getItem(LEGACY_THEME_KEY)) ??
      "light"
    );
  } catch {
    return "light";
  }
}

export function resolveTheme(
  preference: ThemePreference,
  prefersDark: boolean,
): ResolvedTheme {
  if (preference === "system") return prefersDark ? "dark" : "light";
  return preference;
}

function systemPrefersDark(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-color-scheme: dark)").matches
  );
}

export function useAstriGuardTheme(): {
  preference: ThemePreference;
  resolved: ResolvedTheme;
  setPreference: (next: ThemePreference) => void;
} {
  const [preference, setPreferenceState] = useState<ThemePreference>(() =>
    readThemePreference(),
  );
  const [prefersDark, setPrefersDark] = useState<boolean>(systemPrefersDark);

  const resolved = resolveTheme(preference, prefersDark);

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const onChange = (event: MediaQueryListEvent) =>
      setPrefersDark(event.matches);
    setPrefersDark(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  useEffect(() => {
    if (typeof document !== "undefined") {
      document.documentElement.dataset.theme = resolved;
      const meta = document.querySelector('meta[name="theme-color"]');
      if (meta) {
        meta.setAttribute("content", resolved === "dark" ? "#0d0d12" : "#fafafa");
      }
    }
    try {
      localStorage.setItem(THEME_PREF_KEY, preference);
      localStorage.setItem(LEGACY_THEME_KEY, JSON.stringify(resolved));
    } catch {
      // Storage may be unavailable in restricted contexts.
    }
  }, [preference, resolved]);

  return {
    preference,
    resolved,
    setPreference: setPreferenceState,
  };
}
