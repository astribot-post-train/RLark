import { useState } from "react";
import { useAutoRefresh } from "../../hooks";

// What a page reads when it opens, every interval, and when deps change or refresh is called. A failed read is named
// in error until the next one succeeds; read itself keeps what it read before.
export function usePolledRead(read: () => Promise<void>, interval: number, deps: unknown[] = []) {
  const [error, setError] = useState("");
  const { refresh } = useAutoRefresh(
    async () => {
      try {
        await read();
        setError("");
      } catch (reason) {
        setError((reason as Error).message);
      }
    },
    interval,
    deps,
  );
  return { error, refresh };
}
