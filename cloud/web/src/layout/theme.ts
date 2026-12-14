// Licht of donker. Licht is de standaard; de keuze staat in localStorage en komt als data-theme op <html>
// (index.html zet hem al vóór het tekenen, zodat er geen flits is).
import { useCallback, useEffect, useState } from "react";

export type Theme = "licht" | "donker";
const KEY = "slingbag.thema";

export function storedTheme(): Theme {
  try {
    return localStorage.getItem(KEY) === "donker" ? "donker" : "licht";
  } catch {
    return "licht";
  }
}

export function applyTheme(theme: Theme) {
  document.documentElement.dataset["theme"] = theme === "donker" ? "dark" : "light";
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", theme === "donker" ? "#0a101c" : "#0e1726");
}

export function useTheme(): [Theme, () => void] {
  const [theme, setTheme] = useState<Theme>(storedTheme);
  useEffect(() => applyTheme(theme), [theme]);
  const toggle = useCallback(() => {
    setTheme((current) => {
      const next = current === "donker" ? "licht" : "donker";
      try {
        localStorage.setItem(KEY, next);
      } catch {
        // opslag geblokkeerd: de keuze geldt dan alleen voor deze sessie
      }
      return next;
    });
  }, []);
  return [theme, toggle];
}
