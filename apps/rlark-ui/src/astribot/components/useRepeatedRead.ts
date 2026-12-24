import { useEffect, useState } from "react";
import { ApiError } from "../../api";

export interface Reading<T> {
  data?: T;
  failure?: "denied" | "unavailable";
}

interface RepeatedReadOptions {
  // How long after an answer, and after a failure, it reads again.
  refreshMs: number;
  retryMs: number;
  // Reads nothing while the tab is hidden, and at once when it is shown again.
  pauseWhenHidden?: boolean;
}

// Reads at once and again after each answer, never two at a time. Another read function starts over from nothing.
export function useRepeatedRead<T>(
  read: (signal: AbortSignal) => Promise<T>,
  { refreshMs, retryMs, pauseWhenHidden = false }: RepeatedReadOptions,
) {
  const [reading, setReading] = useState<Reading<T>>({});
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;
    let busy = false;
    const paused = () => pauseWhenHidden && document.hidden;

    async function refresh() {
      if (busy || paused()) return;
      busy = true;
      let next: Reading<T>;
      try {
        next = { data: await read(signal) };
      } catch (error) {
        const denied = error instanceof ApiError && error.status === 403;
        next = { failure: denied ? "denied" : "unavailable" };
      }
      busy = false;
      if (signal.aborted) return;
      setReading(next);
      if (!paused()) timer = window.setTimeout(refresh, next.failure ? retryMs : refreshMs);
    }

    const onVisibilityChange = () => {
      window.clearTimeout(timer);
      void refresh();
    };
    if (pauseWhenHidden) document.addEventListener("visibilitychange", onVisibilityChange, { signal });
    setReading({});
    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [read, refreshMs, retryMs, pauseWhenHidden]);
  return reading;
}
