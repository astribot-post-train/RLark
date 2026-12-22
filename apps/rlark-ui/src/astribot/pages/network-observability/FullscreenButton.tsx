import type { RefObject } from "react";
import { Scan } from "lucide-react";
import { bilingual } from "../../i18n";

/** Shows target alone on the screen, or leaves full screen again. */
export function FullscreenButton({
  target,
  className,
  zh,
}: {
  target: RefObject<HTMLElement | null>;
  className?: string;
  zh: boolean;
}) {
  if (!document.fullscreenEnabled) return null;
  // The browser refuses without a user gesture or a permission; the page then simply stays as it is.
  const toggle = () => {
    if (document.fullscreenElement === target.current)
      void document.exitFullscreen().catch(() => {});
    else void target.current?.requestFullscreen().catch(() => {});
  };
  return (
    <button type="button" className={className} onClick={toggle}>
      <Scan size={15} aria-hidden="true" />
      {bilingual(zh)("全屏", "Fullscreen")}
    </button>
  );
}
