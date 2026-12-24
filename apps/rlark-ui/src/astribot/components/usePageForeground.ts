import { useEffect, useState } from "react";

export function usePageForeground() {
  const [foreground, setForeground] = useState(!document.hidden);
  useEffect(() => {
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, []);
  return foreground;
}
