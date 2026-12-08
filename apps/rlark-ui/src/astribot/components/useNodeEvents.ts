import { useEffect, useRef } from "react";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";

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
    const abort = new AbortController();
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
    const follow = async () => {
      while (!abort.signal.aborted) {
        try {
          await stationsApi.followNodes(({ type, node }) => {
            pending.set(
              `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
              type === "DELETED" ? null : node,
            );
            timer ||= window.setTimeout(flush, FLUSH_MS);
          }, abort.signal);
        } catch {
          // The page's own refresh goes on; the stream is begun anew below.
        }
        await new Promise((resolve) =>
          window.setTimeout(resolve, RECONNECT_MS),
        );
      }
    };
    void follow();
    return () => {
      abort.abort();
      window.clearTimeout(timer);
    };
  }, [enabled]);
}
