import { useEffect, useRef, useState } from "react";

// The request bookkeeping shared by robot power and machine restart: the page's message for the latest press, each
// robot's request by key, and timers that die with the page. A key's generation is the request that owns it now, so an
// older observation stops touching a key a newer request took over; a finished request lingers, then goes.
export function useTrackedRequests<R, G>(lingerMs: number) {
  const [pending, setPending] = useState(false);
  const [message, setMessage] = useState("");
  const [activeLabel, setActiveLabel] = useState("");
  const [failed, setFailed] = useState(false);
  const [requests, setRequests] = useState<Record<string, R>>({});
  const generations = useRef(new Map<string, G>());
  const mounted = useRef(true);
  const timers = useRef<number[]>([]);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      timers.current.forEach((timer) => window.clearTimeout(timer));
      timers.current = [];
    };
  }, []);

  const current = (key: string, generation: G) => mounted.current && generations.current.get(key) === generation;
  const schedule = (callback: () => void, delay: number) => {
    timers.current.push(window.setTimeout(callback, delay));
  };
  const update = (key: string, generation: G, patch: Partial<R>) => {
    if (!current(key, generation)) return;
    setRequests((all) => (all[key] ? { ...all, [key]: { ...all[key], ...patch } } : all));
  };
  const linger = (key: string, generation: G) =>
    schedule(() => {
      if (!current(key, generation)) return;
      generations.current.delete(key);
      setRequests((all) => {
        const { [key]: _gone, ...rest } = all;
        return rest;
      });
    }, lingerMs);
  const begin = (label: string) => {
    setPending(true);
    setActiveLabel(label);
    setMessage("");
    setFailed(false);
  };
  const report = (text: string, isFailure: boolean) => {
    setFailed(isFailure);
    setMessage(text);
  };
  const clear = () => {
    setMessage("");
    setFailed(false);
    setActiveLabel("");
  };

  return {
    view: { pending, message, activeLabel, failed, requests, clear },
    setPending, setRequests, generations, mounted, current, schedule, update, linger, begin, report,
  };
}
