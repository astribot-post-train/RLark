type Read = (signal: AbortSignal) => Promise<number | undefined>;

// Runs read again and again, one at a time, until stopped: at once, or firstDelayMs later, then each time as many
// milliseconds after the last one as that one answered. A read that answers nothing is the last. Returns what stops
// it, which also aborts the read under way.
export function pollSerially(read: Read, firstDelayMs?: number) {
  const closing = new AbortController();
  const { signal } = closing;
  let timer: ReturnType<typeof setTimeout>;
  const round = async () => {
    const delayMs = await read(signal);
    if (delayMs !== undefined && !signal.aborted) timer = setTimeout(() => void round(), delayMs);
  };
  if (firstDelayMs === undefined) void round();
  else timer = setTimeout(() => void round(), firstDelayMs);
  return () => {
    closing.abort();
    clearTimeout(timer);
  };
}

// Polls serially while the tab is visible: a hidden tab stops it, and one shown again reads at once. onStop is told of
// each stop, the last one included. Returns what stops it for good.
export function pollWhileVisible(read: Read, { firstDelayMs, onStop }: { firstDelayMs?: number; onStop: () => void }) {
  let stopPolling: (() => void) | undefined;
  const stop = () => {
    if (!stopPolling) return;
    stopPolling();
    stopPolling = undefined;
    onStop();
  };
  const visibility = () => {
    if (document.hidden) stop();
    else stopPolling ??= pollSerially(read);
  };
  document.addEventListener("visibilitychange", visibility);
  if (!document.hidden) stopPolling = pollSerially(read, firstDelayMs);
  return () => {
    document.removeEventListener("visibilitychange", visibility);
    stop();
  };
}
