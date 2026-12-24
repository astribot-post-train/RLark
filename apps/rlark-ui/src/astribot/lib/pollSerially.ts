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
