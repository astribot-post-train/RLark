import { useEffect, useState, type RefObject } from "react";

// Whether the element is on screen in a tab that is in front.
export function useWatched(element: RefObject<HTMLElement | null>) {
  const [onScreen, setOnScreen] = useState(false);
  const [foreground, setForeground] = useState(!document.hidden);
  useEffect(() => {
    const observer = new IntersectionObserver((entries) => setOnScreen(entries.at(-1)!.isIntersecting));
    observer.observe(element.current!);
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", visibility);
    };
  }, [element]);
  return onScreen && foreground;
}
