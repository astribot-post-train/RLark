import { useEffect, useState } from "react";

// What a page reads when it opens and again when deps change or reload is called. The next read, or the page's end,
// aborts the one before: read looks at its signal before it keeps an answer. Without enabled only a reload reads.
export function useAbortableRead(
  read: (signal: AbortSignal) => Promise<void>,
  deps: unknown[],
  {
    errorText = (reason) => (reason as Error).message,
    enabled = true,
  }: { errorText?: (reason: unknown) => string; enabled?: boolean } = {},
) {
  const [loading, setLoading] = useState(enabled);
  const [error, setError] = useState("");
  const [reloads, setReloads] = useState(0);

  useEffect(() => {
    if (!enabled && reloads === 0) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setError("");
    read(signal)
      .catch((reason: unknown) => {
        if (!signal.aborted) setError(errorText(reason));
      })
      .finally(() => {
        if (!signal.aborted) setLoading(false);
      });
    return () => controller.abort();
    // read, errorText and enabled follow deps, which the caller names.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, reloads]);

  return { loading, error, reload: () => setReloads((count) => count + 1) };
}
