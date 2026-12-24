import { useEffect, useRef, useState } from "react";

// Timers that end with the page, and whether it is still open.
function usePageTimers() {
  const mounted = useRef(true);
  const timers = useRef(new Set<number>());

  useEffect(() => {
    mounted.current = true;
    const running = timers.current;
    return () => {
      mounted.current = false;
      running.forEach((timer) => window.clearTimeout(timer));
      running.clear();
    };
  }, []);

  const schedule = (callback: () => void, delay: number) => {
    const timer = window.setTimeout(() => {
      timers.current.delete(timer);
      return callback();
    }, delay);
    timers.current.add(timer);
  };
  return { mounted, schedule };
}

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
  const { mounted, schedule } = usePageTimers();

  const current = (key: string, generation: G) => mounted.current && generations.current.get(key) === generation;
  const update = (key: string, generation: G, patch: Partial<R>) => {
    if (!current(key, generation)) return;
    setRequests((all) => (all[key] ? { ...all, [key]: { ...all[key], ...patch } } : all));
  };
  const linger = (key: string, generation: G) =>
    schedule(() => {
      if (!current(key, generation)) return;
      generations.current.delete(key);
      setRequests((all) => Object.fromEntries(Object.entries(all).filter(([other]) => other !== key)));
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
    setPending,
    setRequests,
    generations,
    mounted,
    current,
    schedule,
    update,
    linger,
    begin,
    report,
  };
}
