import { useEffect, useState } from "react";
import { requestJson } from "../../api.js";
import { camerasPath } from "../lib/cameraRequests";
import type { CamerasReport } from "../lib/cameras";
import { pollSerially } from "../lib/pollSerially";
import { usePageForeground } from "./usePageForeground";

const EVERY_MS = 2000;
const TIMEOUT_MS = 5000;

// The robot's live camera report, read every 2 s while active and the page is in front; failure is why it was not read.
export function useNodeCameras(robot: boolean, node: string, namespace: string, active: boolean) {
  const [read, setRead] = useState<{ report?: CamerasReport; failure: string }>({ failure: "" });
  const shown = usePageForeground() && robot && active;

  useEffect(() => setRead({ failure: "" }), [node, namespace]);

  useEffect(() => {
    if (!shown) return;
    return pollSerially(async (closed) => {
      const signal = AbortSignal.any([closed, AbortSignal.timeout(TIMEOUT_MS)]);
      const next = await requestJson<CamerasReport>(camerasPath(node, namespace), { signal }).then(
        (report) => ({ report, failure: "" }),
        (error: Error) => ({ failure: error.message }),
      );
      if (!closed.aborted) setRead(next);
      return EVERY_MS;
    });
  }, [shown, node, namespace]);

  return read;
}
