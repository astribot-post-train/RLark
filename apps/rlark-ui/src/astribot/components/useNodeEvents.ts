import { useEffect, useRef } from "react";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";
import { pollSerially } from "../lib/pollSerially";
import { keyOf } from "../lib/stationKeys";

const FLUSH_MS = 50;
const RECONNECT_MS = 1000;

// Each change of a Node the moment it happens, while the page is open: changed ones, and the keys (namespace/name) of
// those gone. Changes that come together are told together.
export function useNodeEvents(
  onChange: (changed: CRDNode[], gone: string[]) => void,
  enabled = true,
) {
  const change = useRef(onChange);
  change.current = onChange;
  useEffect(() => {
    // The public station list does not proxy the management Node stream.
    if (!enabled) return;
    const pending = new Map<string, CRDNode | null>();
    let timer = 0;
    const flush = () => {
      timer = 0;
      const changed: CRDNode[] = [],
        gone: string[] = [];
      pending.forEach((node, key) => {
        if (node) changed.push(node);
        else gone.push(key);
      });
      pending.clear();
      change.current(changed, gone);
    };
    const stop = pollSerially(async (signal) => {
      try {
        await stationsApi.followNodes(({ type, node }) => {
          pending.set(keyOf(node), type === "DELETED" ? null : node);
          timer ||= window.setTimeout(flush, FLUSH_MS);
        }, signal);
      } catch {
        // The page's own refresh goes on; the stream is begun anew.
      }
      return RECONNECT_MS;
    });
    return () => {
      stop();
      window.clearTimeout(timer);
    };
  }, [enabled]);
}
