import { useEffect, useState, type RefObject } from "react";
import { usePageForeground } from "./usePageForeground";

// Whether the element is on screen in a tab that is in front.
export function useWatched(element: RefObject<HTMLElement | null>) {
  const [onScreen, setOnScreen] = useState(false);
  const foreground = usePageForeground();
  useEffect(() => {
    const observer = new IntersectionObserver((entries) => setOnScreen(entries.at(-1)!.isIntersecting));
    observer.observe(element.current!);
    return () => observer.disconnect();
  }, [element]);
  return onScreen && foreground;
}
