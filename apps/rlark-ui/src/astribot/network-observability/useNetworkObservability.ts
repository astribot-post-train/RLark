import { useEffect, useRef, useState } from "react";
import { networkObservabilityApi, type NetworkPathSummary, type NetworkPathsSort } from "./api";
import {
  NetworkObservabilityController,
  type NetworkObservabilityState,
  type NetworkTableQuery,
} from "../lib/networkController";
import { withWebBase } from "../lib/webBase";
import {
  buildNetworkObservabilityPath,
  parseNetworkObservabilityScope,
  type NetworkObservabilityScope,
} from "./scope";

// The page's controller and its address: a scope change is pushed to the URL and back/forward follows it; a new
// scope, filter or sort starts paging over from the first page.
export function useNetworkObservability() {
  const [cursorHistory, setCursorHistory] = useState<string[]>([]);
  const anomalyCursorRef = useRef(0);
  const [controller] = useState(() =>
    new NetworkObservabilityController(networkObservabilityApi, parseNetworkObservabilityScope(window.location.search)),
  );
  const [state, setState] = useState<NetworkObservabilityState>(() => controller.getState());

  useEffect(() => {
    const unsubscribe = controller.subscribe(setState);
    controller.start();
    const handlePopState = () => {
      const parsed = parseNetworkObservabilityScope(window.location.search);
      const current = controller.getState().scope;
      if (parsed.cluster !== current.cluster || parsed.node !== current.node) {
        setCursorHistory([]);
        void controller.setScope(parsed);
      }
    };
    window.addEventListener("popstate", handlePopState);
    return () => {
      window.removeEventListener("popstate", handlePopState);
      unsubscribe();
      controller.stop();
    };
  }, [controller]);

  const syncScope = (nextScope: NetworkObservabilityScope, pathId?: string) => {
    const nextPath = withWebBase(buildNetworkObservabilityPath(nextScope));
    if (window.location.pathname + window.location.search !== nextPath) {
      window.history.pushState({}, "", nextPath);
    }
    setCursorHistory([]);
    void controller.setScope(nextScope, pathId);
  };
  const query = (patch: Partial<NetworkTableQuery>) => {
    setCursorHistory([]);
    void controller.setTableQuery(patch);
  };
  const sort = (column: NetworkPathsSort) =>
    query({ sort: column, order: state.tableQuery.sort === column && state.tableQuery.order === "asc" ? "desc" : "asc" });
  const nextPage = () => {
    setCursorHistory((prev) => [...prev, state.tableQuery.cursor]);
    void controller.setTableQuery({ cursor: state.paths!.nextCursor! });
  };
  const previousPage = () => {
    setCursorHistory((prev) => prev.slice(0, -1));
    void controller.setTableQuery({ cursor: cursorHistory[cursorHistory.length - 1] });
  };
  // Each press opens the next anomalous path; from the global view it first narrows the scope to the path's cluster.
  const locateAnomaly = (paths: NetworkPathSummary[]) => {
    if (paths.length === 0) return;
    const target = paths[anomalyCursorRef.current++ % paths.length];
    if (state.scope.cluster || state.scope.node) void controller.selectPath(target.pathId);
    else syncScope({ cluster: target.source.clusterId, node: "" }, target.pathId);
  };
  return {
    controller, state, syncScope, query, sort, nextPage, previousPage, locateAnomaly,
    hasPreviousPage: cursorHistory.length > 0,
  };
}
