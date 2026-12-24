import { useCallback, useRef, useState } from "react";

type Name<T> = keyof T & string;
type ReadFailure<T> = { name: Name<T>; message: string };

// The reads a page shows together. One that fails keeps the value read before and is named in failures. An answer that
// comes in after that of a newer load is dropped.
export function useKeptReads<T extends object>(initial: T) {
  const [values, setValues] = useState(initial);
  const [failures, setFailures] = useState<ReadFailure<T>[]>([]);
  const loads = useRef({ started: 0, shown: 0 });

  const load = useCallback(async (reads: { [K in keyof T]: Promise<T[K]> }) => {
    const order = ++loads.current.started;
    const names = Object.keys(reads) as Name<T>[];
    const results = await Promise.allSettled(names.map((name) => reads[name]));
    if (order < loads.current.shown) return;
    loads.current.shown = order;

    const answered: Partial<T> = {};
    const failed: ReadFailure<T>[] = [];
    results.forEach((result, index) => {
      const name = names[index];
      if (result.status === "fulfilled") answered[name] = result.value;
      else failed.push({ name, message: (result.reason as Error).message });
    });
    setValues((current) => ({ ...current, ...answered }));
    setFailures(failed);
  }, []);

  return { values, failures, load };
}
