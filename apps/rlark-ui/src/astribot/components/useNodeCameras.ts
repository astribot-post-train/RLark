import { useEffect, useState } from "react";
import { requestJson } from "../../api.js";
import { camerasPath, type CamerasReport } from "../lib/cameras";

const EVERY_MS = 2000;
const TIMEOUT_MS = 5000;

// The robot's live camera report, read every 2 s while active and the page is in front; failure is why it was not read.
export function useNodeCameras(robot: boolean, node: string, namespace: string, active: boolean) {
  const [read, setRead] = useState<{ report?: CamerasReport; failure: string }>({ failure: "" });

  useEffect(() => setRead({ failure: "" }), [node, namespace]);

  useEffect(() => {
    if (!robot || !active) return;
    const closing = new AbortController();
    let timer = 0;
    const ask = async () => {
      if (!document.hidden) {
        const signal = AbortSignal.any([closing.signal, AbortSignal.timeout(TIMEOUT_MS)]);
        const next = await requestJson<CamerasReport>(camerasPath(node, namespace), { signal }).then(
          (report) => ({ report, failure: "" }),
          (error: Error) => ({ failure: error.message }),
        );
        if (closing.signal.aborted) return;
        setRead(next);
      }
      timer = window.setTimeout(() => void ask(), EVERY_MS);
    };
    void ask();
    return () => {
      closing.abort();
      window.clearTimeout(timer);
    };
  }, [robot, active, node, namespace]);

  return read;
}
