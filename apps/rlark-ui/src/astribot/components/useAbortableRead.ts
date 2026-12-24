import { useCallback, useEffect, useRef, useState } from "react";

const messageOf = (reason: unknown) => (reason as Error).message;

// One read at a time: a new load, or cancel, aborts the one that runs. read looks at its signal before it keeps an
// answer.
export function useLatestRead(
  read: (signal: AbortSignal) => Promise<void>,
  { errorText = messageOf, loadsAtOnce = true }: { errorText?: (reason: unknown) => string; loadsAtOnce?: boolean } = {},
) {
  const [loading, setLoading] = useState(loadsAtOnce);
  const [error, setError] = useState("");
  const running = useRef<AbortController | null>(null);
  const cancel = useCallback(() => running.current?.abort(), []);

  const load = async () => {
    cancel();
    const controller = new AbortController();
    const { signal } = controller;
    running.current = controller;
    setLoading(true);
    setError("");
    try {
      await read(signal);
    } catch (reason) {
      if (!signal.aborted) setError(errorText(reason));
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  };
  return { loading, error, load, cancel };
}

// What a page reads when it opens and again when deps change or reload is called; the page's end aborts the read that
// runs. Without enabled only a reload reads.
export function useAbortableRead(
  read: (signal: AbortSignal) => Promise<void>,
  deps: unknown[],
  { errorText, enabled = true }: { errorText?: (reason: unknown) => string; enabled?: boolean } = {},
) {
  const { loading, error, load, cancel } = useLatestRead(read, { errorText, loadsAtOnce: enabled });
  const [reloads, setReloads] = useState(0);

  useEffect(() => {
    if (!enabled && reloads === 0) return;
    void load();
    return cancel;
    // load and enabled follow deps, which the caller names.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, reloads]);

  return { loading, error, reload: () => setReloads((count) => count + 1) };
}
