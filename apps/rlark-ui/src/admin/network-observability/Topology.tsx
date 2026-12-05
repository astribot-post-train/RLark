import { useMemo, type CSSProperties } from "react";
import type {
  NetworkClusterRef,
  NetworkNodeRef,
  NetworkPathSummary,
} from "../../api";
import type { NetworkObservabilityScope } from "../../utils/route";
import {
  aggregateMetricLabel,
  buildClusterTopology,
  buildNodeMatrix,
  isAnomalousPath,
  matrixMetricIntensity,
  type ClusterTopologyEdge,
  type NetworkMapMetric,
  type OverlayLayers,
} from "../../utils/networkObservability";

interface TopologyProps {
  zh: boolean;
  clusters: NetworkClusterRef[];
  nodes: NetworkNodeRef[];
  paths: NetworkPathSummary[];
  scope: NetworkObservabilityScope;
  metric: NetworkMapMetric;
  overlays: OverlayLayers;
  selectedPathId: string | null;
  onScope: (scope: NetworkObservabilityScope, pathId?: string) => void;
  onPath: (pathId: string) => void;
}

function clusterEdgeGeometry(edge: ClusterTopologyEdge) {
  const { x1, y1, x2, y2, cx, cy } = edge;
  if (edge.isLoop) {
    // The builder places the loop control point outward from the graph center.
    const length = Math.hypot(cx - x1, cy - y1) || 1;
    const [ux, uy] = [(cx - x1) / length, (cy - y1) / length];
    const [px, py] = [-uy, ux];
    const reach = 1 / Math.max(Math.abs(ux) / 68, Math.abs(uy) / 24);
    const at = (along: number, across: number) =>
      `${x1 + ux * along + px * across} ${y1 + uy * along + py * across}`;
    return {
      path: `M ${at(reach, -27)} C ${at(reach + 74, -60)}, ${at(reach + 74, 60)}, ${at(reach, 27)}`,
      labelX: x1 + ux * (reach + 78),
      labelY: y1 + uy * (reach + 78),
    };
  }
  // Start and end at the cluster box, with the arrow tip outside its border.
  function boxEdge(x: number, y: number): [number, number] {
    const dx = cx - x;
    const dy = cy - y;
    const scale = 1 / Math.max(Math.abs(dx) / 70, Math.abs(dy) / 26);
    return [x + dx * scale, y + dy * scale];
  }
  const [startX, startY] = boxEdge(x1, y1);
  const [endX, endY] = boxEdge(x2, y2);
  // Label near the source so opposite directions and inward curves don't stack at the center.
  const t = 0.3;
  const point = (start: number, control: number, end: number) =>
    (1 - t) ** 2 * start + 2 * t * (1 - t) * control + t ** 2 * end;
  return {
    path: `M ${startX} ${startY} Q ${cx} ${cy} ${endX} ${endY}`,
    labelX: point(startX, cx, endX),
    labelY: point(startY, cy, endY),
  };
}

function ClusterTopology({
  zh,
  clusters,
  nodes,
  paths,
  metric,
  overlays,
  onScope,
}: TopologyProps) {
  const graph = useMemo(
    () => buildClusterTopology(clusters, nodes, paths),
    [clusters, nodes, paths],
  );
  const names = new Map(graph.nodes.map((node) => [node.id, node.name]));
  return (
    <div className="netobs-graph-wrap">
      <svg
        className="netobs-svg"
        viewBox={`0 0 ${graph.width} ${graph.height}`}
        role="group"
        aria-label={zh ? "集群路径拓扑" : "Cluster path topology"}
      >
        <defs>
          <marker
            id="netobs-edge-arrow"
            viewBox="0 0 8 8"
            refX="7"
            refY="4"
            markerWidth="7"
            markerHeight="7"
            orient="auto"
            markerUnits="userSpaceOnUse"
          >
            <path d="M 0 0 L 8 4 L 0 8 Z" fill="context-stroke" />
          </marker>
        </defs>
        {graph.edges.map((edge) => {
          const { path, labelX, labelY } = clusterEdgeGeometry(edge);
          const ratio = zh
            ? `${edge.anomalyCount}/${edge.pathCount} 异常`
            : `${edge.anomalyCount}/${edge.pathCount} anomalous`;
          const metricText = aggregateMetricLabel(edge.paths, metric, overlays);
          const activate = () =>
            onScope(
              { cluster: edge.sourceClusterId, node: "" },
              edge.worstPath.pathId,
            );
          return (
            <g
              key={edge.id}
              className="netobs-edge-group"
              role="button"
              tabIndex={0}
              data-cluster-loop={edge.isLoop || undefined}
              aria-label={`${names.get(edge.sourceClusterId)} → ${names.get(edge.destinationClusterId)} · ${ratio} · ${metricText}`}
              onClick={activate}
              onKeyDown={(event) => {
                if (event.key === "Enter" || event.key === " ") {
                  event.preventDefault();
                  activate();
                }
              }}
            >
              <path d={path} className="netobs-edge-target" />
              <path
                d={path}
                className={`netobs-edge-path ${edge.dashed ? "dashed" : ""}`}
                markerEnd="url(#netobs-edge-arrow)"
              />
              <g transform={`translate(${labelX}, ${labelY})`}>
                <rect
                  x={-51}
                  y={-18}
                  width={102}
                  height={36}
                  rx={8}
                  className={`netobs-badge-bg ${edge.anomalyCount ? "netobs-badge-anomaly" : ""}`}
                />
                <text textAnchor="middle" y={-3} className="netobs-badge-text">
                  {ratio}
                </text>
                <text textAnchor="middle" y={11} className="netobs-node-sub">
                  {metricText}
                </text>
              </g>
            </g>
          );
        })}
        {graph.nodes.map((node) => {
          const activate = () => onScope({ cluster: node.id, node: "" });
          return (
            <g
              key={node.id}
              transform={`translate(${node.x}, ${node.y})`}
              className="netobs-node-group"
              role="button"
              tabIndex={0}
              aria-label={`${node.name} · ${node.nodeCount} ${zh ? "节点" : "nodes"}`}
              onClick={activate}
              onKeyDown={(event) => {
                if (event.key === "Enter" || event.key === " ") {
                  event.preventDefault();
                  activate();
                }
              }}
            >
              <rect
                x={-68}
                y={-24}
                width={136}
                height={48}
                rx={10}
                className="netobs-cluster-box"
              />
              <text textAnchor="middle" y={-4} className="netobs-node-title">
                {node.name}
              </text>
              <text textAnchor="middle" y={14} className="netobs-node-sub">
                {zh ? `${node.nodeCount} 节点` : `${node.nodeCount} nodes`}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

function NodeMatrix({
  zh,
  clusters,
  nodes,
  paths,
  scope,
  metric,
  overlays,
  selectedPathId,
  onScope,
  onPath,
}: TopologyProps) {
  const matrix = useMemo(
    () => buildNodeMatrix(nodes, paths, scope),
    [nodes, paths, scope],
  );
  const cells = useMemo(
    () =>
      matrix.entries.map(
        ({ paths: routes, sourceIndex, destinationIndex }) => ({
          routes,
          sourceIndex,
          destinationIndex,
          intensity: matrixMetricIntensity(routes, metric, overlays),
          label: aggregateMetricLabel(routes, metric, overlays),
          anomalous: routes.some(isAnomalousPath),
          stale: routes.every(
            (route) =>
              (metric === "rate" ? route.business : route.probe)?.state ===
              "stale",
          ),
        }),
      ),
    [matrix, metric, overlays],
  );
  const names = new Map(
    clusters.map((cluster) => [cluster.id, cluster.name || cluster.id]),
  );
  const gridStyle: CSSProperties = {
    gridTemplateColumns: `max-content repeat(${matrix.nodes.length}, var(--netobs-cell-size))`,
    gridTemplateRows: `auto auto repeat(${matrix.nodes.length}, var(--netobs-cell-size))`,
  };
  return (
    <>
      <div className="netobs-matrix-key">
        <span>
          {zh
            ? `${matrix.nodes.length} 节点 · ${paths.length} 条有向路径`
            : `${matrix.nodes.length} nodes · ${paths.length} directed paths`}
        </span>
        <span className="netobs-matrix-scale">
          0 <i aria-hidden="true" />{" "}
          {metric === "rtt"
            ? "≥150 ms"
            : metric === "loss"
              ? "100%"
              : "≥100 Mbps"}
        </span>
        <span>
          <i className="netobs-matrix-key-missing" />
          {zh ? "无读数" : "No reading"}
        </span>
        <span>
          <i className="netobs-matrix-key-anomaly" />
          {zh ? "异常" : "Anomalous"}
        </span>
      </div>
      <div
        className="netobs-matrix-scroll"
        role="region"
        aria-label={zh ? "有向节点矩阵" : "Directed node matrix"}
        tabIndex={0}
      >
        <div className="netobs-matrix" style={gridStyle}>
          <div className="netobs-matrix-corner">
            {zh ? "目的 → / 源 ↓" : "Destination → / Source ↓"}
          </div>
          {matrix.groups.map((group) => (
            <span
              className="netobs-matrix-cluster"
              key={group.clusterId}
              title={names.get(group.clusterId) ?? group.clusterId}
              style={{
                gridRow: 1,
                gridColumn: `${group.start + 2} / span ${group.size}`,
              }}
            >
              {names.get(group.clusterId) ?? group.clusterId}
            </span>
          ))}
          {matrix.groups.flatMap((source) =>
            matrix.groups.map((destination) => (
              <div
                className={`netobs-matrix-block ${source === destination ? "local" : ""}`}
                key={`${source.start}:${destination.start}`}
                aria-hidden="true"
                style={{
                  gridRow: `${source.start + 3} / span ${source.size}`,
                  gridColumn: `${destination.start + 2} / span ${destination.size}`,
                }}
              />
            )),
          )}
          {matrix.nodes.map((node, index) => (
            <span
              className="netobs-matrix-column"
              key={node.uid}
              aria-hidden="true"
              style={{ gridRow: 2, gridColumn: index + 2 }}
              title={node.name}
            >
              {node.name}
            </span>
          ))}
          {matrix.nodes.map((node, index) => (
            <button
              type="button"
              className="netobs-matrix-row"
              key={node.uid}
              style={{ gridRow: index + 3, gridColumn: 1 }}
              title={`${node.name} (${names.get(node.clusterId) ?? node.clusterId})`}
              aria-label={
                zh
                  ? `筛选节点 ${node.name}（${node.clusterId}）`
                  : `Scope to node ${node.name} (${node.clusterId})`
              }
              aria-pressed={scope.node === node.uid}
              onClick={() =>
                onScope({
                  cluster: scope.cluster,
                  node: scope.node === node.uid ? "" : node.uid,
                })
              }
            >
              {node.name} <small>{node.clusterId}</small>
            </button>
          ))}
          {cells.map(
            ({
              routes,
              sourceIndex,
              destinationIndex,
              intensity,
              label,
              anomalous,
              stale,
            }) => {
              const route = routes[0];
              const selectedRoute = routes.find(
                ({ pathId }) => pathId === selectedPathId,
              );
              const description = `${route.source.name} → ${route.destination.name} · ${label}${anomalous ? (zh ? " · 异常" : " · Anomalous") : ""}${stale ? (zh ? " · 过期" : " · Stale") : ""}${routes.length > 1 ? ` · ${routes.length} ${zh ? "条路由" : "routes"}` : ""}`;
              return (
                <button
                  type="button"
                  key={`${route.source.uid}→${route.destination.uid}`}
                  className={`netobs-matrix-cell ${intensity == null ? "missing" : ""} ${anomalous ? "anomalous" : ""} ${stale ? "stale" : ""}`}
                  style={
                    {
                      gridRow: sourceIndex + 3,
                      gridColumn: destinationIndex + 2,
                      "--netobs-intensity": `${intensity ?? 0}`,
                    } as CSSProperties
                  }
                  aria-label={description}
                  title={description}
                  aria-pressed={selectedRoute !== undefined}
                  onClick={() => onPath(selectedRoute?.pathId ?? route.pathId)}
                >
                  {routes.length > 1 ? routes.length : null}
                </button>
              );
            },
          )}
        </div>
      </div>
    </>
  );
}

export function Topology(props: TopologyProps) {
  return props.scope.cluster || props.scope.node ? (
    <NodeMatrix {...props} />
  ) : (
    <ClusterTopology {...props} />
  );
}
