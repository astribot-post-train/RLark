import { useEffect, useMemo, useState } from "react";
import type {
  NetworkClusterRef,
  NetworkNodeRef,
  NetworkPathSummary,
} from "../../../api";
import type { NetworkObservabilityScope } from "../../../utils/route";
import {
  classifyPathStatus,
  formatDirectionalRate,
  formatNoReplyRate,
  formatRttMs,
} from "../../../utils/networkObservability";
import {
  findReversePath,
  layoutLiveTopology,
  linkKind,
  recordedTransportLabel,
  type LivePath,
} from "./model";
import "./live-topology.css";

interface LiveTopologyProps {
  zh: boolean;
  clusters: NetworkClusterRef[];
  nodes: NetworkNodeRef[];
  paths: NetworkPathSummary[];
  scope: NetworkObservabilityScope;
  paused: boolean;
  showBusiness: boolean;
  showDiagnostic: boolean;
  selectedPathId: string | null;
  onSelect: (pathId: string) => void;
  onScope: (scope: NetworkObservabilityScope) => void;
}

function toLivePath(path: NetworkPathSummary): LivePath {
  return {
    pathId: path.pathId,
    sourceUid: path.source.uid,
    destinationUid: path.destination.uid,
    sourceClusterId: path.source.clusterId,
    destinationClusterId: path.destination.clusterId,
    transport: path.transport,
    business: path.business,
  };
}

function useReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() =>
    typeof window !== "undefined"
      ? window.matchMedia("(prefers-reduced-motion: reduce)").matches
      : false,
  );
  useEffect(() => {
    const media = window.matchMedia("(prefers-reduced-motion: reduce)");
    const onChange = () => setReduced(media.matches);
    media.addEventListener("change", onChange);
    setReduced(media.matches);
    return () => media.removeEventListener("change", onChange);
  }, []);
  return reduced;
}

export function LiveTopology({
  zh,
  clusters,
  nodes,
  paths,
  scope,
  paused,
  showBusiness,
  showDiagnostic,
  selectedPathId,
  onSelect,
  onScope,
}: LiveTopologyProps) {
  const reduced = useReducedMotion();
  const livePaths = useMemo(() => paths.map(toLivePath), [paths]);
  const scene = useMemo(
    () =>
      layoutLiveTopology(
        {
          clusters: clusters.map((cluster) => ({
            id: cluster.id,
            name: cluster.name || cluster.id,
          })),
          nodes: nodes.map((node) => ({
            uid: node.uid,
            name: node.name || node.uid,
            clusterId: node.clusterId,
          })),
          paths: livePaths,
        },
        { showBusiness },
      ),
    [clusters, nodes, livePaths, showBusiness],
  );
  const selected = paths.find((path) => path.pathId === selectedPathId) ?? null;
  const reverseId = selected
    ? findReversePath(livePaths, toLivePath(selected))?.pathId
    : null;
  const reverse = reverseId
    ? (paths.find((path) => path.pathId === reverseId) ?? null)
    : null;
  const nodeName = new Map(
    nodes.map((node) => [node.uid, node.name || node.uid]),
  );

  return (
    <div className="live-topo" data-view="live">
      <div
        className={
          "live-topo-scroll" +
          (paused ? " is-paused" : "") +
          (reduced ? " is-reduced" : "")
        }
      >
        <svg
          className="live-topo-svg"
          width={scene.width}
          height={scene.height}
          viewBox={`0 0 ${scene.width} ${scene.height}`}
          role="img"
          aria-label={
            zh
              ? "集群分区、同集群有向 TCP 与跨集群 SSH 中继"
              : "Cluster partitions, directed TCP, and SSH relay"
          }
          data-label-font={scene.labelFont}
        >
          <defs>
            <marker
              id="live-topo-arrow"
              viewBox="0 0 8 8"
              refX="7"
              refY="4"
              markerWidth="6"
              markerHeight="6"
              orient="auto"
            >
              <path d="M0 0 L8 4 L0 8 Z" fill="context-stroke" />
            </marker>
          </defs>
          {scene.clusters.map((cluster) => (
            <g key={cluster.id}>
              <rect
                className={
                  "live-topo-cluster" +
                  (scope.cluster === cluster.id && !scope.node
                    ? " is-selected"
                    : "")
                }
                x={cluster.x}
                y={cluster.y}
                width={cluster.width}
                height={cluster.height}
                rx="12"
                data-cluster-id={cluster.id}
                role="button"
                tabIndex={0}
                aria-label={cluster.name || cluster.id}
                onClick={() => onScope({ cluster: cluster.id, node: "" })}
                onKeyDown={(event) => {
                  if (event.key !== "Enter" && event.key !== " ") return;
                  event.preventDefault();
                  onScope({ cluster: cluster.id, node: "" });
                }}
              />
              <text
                className="live-topo-cluster-label"
                x={cluster.x + 16}
                y={cluster.y + 30}
              >
                <title>{cluster.name || cluster.id}</title>
                {cluster.label || cluster.id}
              </text>
            </g>
          ))}
          {scene.relay && (
            <g>
              <rect
                className="live-topo-relay"
                x={scene.relay.x}
                y={scene.relay.y}
                width={scene.relay.width}
                height={scene.relay.height}
                rx="10"
              />
              <text
                className="live-topo-relay-label"
                x={scene.relay.x + scene.relay.width / 2}
                y={scene.relay.y + 24}
                textAnchor="middle"
              >
                {zh ? "SSH 中继" : "SSH relay"}
              </text>
              <text
                className="live-topo-relay-label"
                x={scene.relay.x + scene.relay.width / 2}
                y={scene.relay.y + 42}
                textAnchor="middle"
              >
                {zh ? "逻辑路由" : "Logical route"}
              </text>
            </g>
          )}
          {scene.edges.map((edge) => {
            const path = paths.find((item) => item.pathId === edge.pathId);
            const tone = path
              ? classifyPathStatus(path, zh ? "zh" : "en").tone
              : "muted";
            const selectedEdge = edge.pathId === selectedPathId;
            const reverseEdge = edge.pathId === reverseId;
            return (
              <g
                key={edge.pathId}
                data-kind={edge.kind}
                data-path-id={edge.pathId}
                role="button"
                tabIndex={0}
                aria-pressed={edge.pathId === selectedPathId}
                aria-label={`${nodeName.get(edge.sourceUid) ?? edge.sourceUid} → ${nodeName.get(edge.destinationUid) ?? edge.destinationUid}`}
                onClick={() => onSelect(edge.pathId)}
                onKeyDown={(event) => {
                  if (event.key !== "Enter" && event.key !== " ") return;
                  event.preventDefault();
                  onSelect(edge.pathId);
                }}
              >
                <path className="live-topo-hit" d={edge.d} />
                <path
                  className={
                    "live-topo-edge is-" +
                    tone +
                    (selectedEdge ? " is-selected" : "") +
                    (reverseEdge ? " is-reverse" : "")
                  }
                  d={edge.d}
                  markerEnd="url(#live-topo-arrow)"
                />
                {edge.motion && !reduced ? (
                  <path
                    className="live-topo-motion"
                    d={edge.d}
                    data-motion="on"
                  />
                ) : null}
                {(edge.ports ?? []).map((port, index) => (
                  <circle
                    key={`${edge.pathId}-port-${index}`}
                    className="live-topo-port"
                    data-port="ssh"
                    cx={port.x}
                    cy={port.y}
                    r={3.5}
                  />
                ))}
              </g>
            );
          })}
          {scene.clusters.flatMap((cluster) =>
            cluster.nodes.map((node) => (
              <g key={node.uid}>
                <rect
                  className={
                    "live-topo-node" +
                    (scope.node === node.uid ? " is-selected" : "")
                  }
                  x={node.x}
                  y={node.y}
                  width={node.width}
                  height={node.height}
                  rx="8"
                  role="button"
                  tabIndex={0}
                  aria-label={node.name}
                  onClick={(event) => {
                    event.stopPropagation();
                    onScope({ cluster: node.clusterId, node: node.uid });
                  }}
                  onKeyDown={(event) => {
                    if (event.key !== "Enter" && event.key !== " ") return;
                    event.preventDefault();
                    onScope({ cluster: node.clusterId, node: node.uid });
                  }}
                />
                <text
                  className="live-topo-node-label"
                  x={node.x + 12}
                  y={node.y + 31}
                >
                  <title>{node.name}</title>
                  {node.label}
                </text>
              </g>
            )),
          )}
        </svg>
      </div>

      {scene.edges.length > 0 && (
        <div
          className="live-topo-lines"
          role="listbox"
          aria-label={zh ? "线路" : "Paths"}
        >
          {scene.edges.map((edge) => {
            const source = nodeName.get(edge.sourceUid) ?? edge.sourceUid;
            const destination =
              nodeName.get(edge.destinationUid) ?? edge.destinationUid;
            const kind =
              edge.kind === "tcp"
                ? zh
                  ? "同集群 TCP"
                  : "Same-cluster TCP"
                : zh
                  ? "跨集群 SSH"
                  : "Cross-cluster SSH";
            return (
              <button
                key={edge.pathId}
                type="button"
                className="live-topo-line"
                role="option"
                data-path-id={edge.pathId}
                data-kind={edge.kind}
                aria-pressed={edge.pathId === selectedPathId}
                aria-selected={edge.pathId === selectedPathId}
                title={`${source} → ${destination}`}
                onClick={() => onSelect(edge.pathId)}
              >
                {source} → {destination} · {kind}
              </button>
            );
          })}
        </div>
      )}

      <div className="live-topo-readout">
        {selected ? (
          <PathReadout
            zh={zh}
            path={selected}
            direction="forward"
            showBusiness={showBusiness}
            showDiagnostic={showDiagnostic}
          />
        ) : (
          <p className="live-topo-note">
            {zh
              ? "选择一条线路查看正向与反向读数。"
              : "Select a path to see its reading and the reverse reading."}
          </p>
        )}
        {selected && reverse ? (
          <PathReadout
            zh={zh}
            path={reverse}
            direction="reverse"
            showBusiness={showBusiness}
            showDiagnostic={showDiagnostic}
          />
        ) : selected ? (
          <article data-direction="reverse" data-reverse="missing">
            <h3>{zh ? "反向" : "Reverse"}</h3>
            <p>{zh ? "反向暂无读数" : "No reverse reading"}</p>
            <div className="live-topo-metrics">
              <Metric label={zh ? "上行 / 下行" : "Up / Down"} value="—" />
              <Metric label="RTT P95" value="—" />
              <Metric label={zh ? "无应答率" : "No Reply Rate"} value="—" />
            </div>
          </article>
        ) : null}
      </div>
    </div>
  );
}

function PathReadout({
  zh,
  path,
  direction,
  showBusiness,
  showDiagnostic,
}: {
  zh: boolean;
  path: NetworkPathSummary;
  direction: "forward" | "reverse";
  showBusiness: boolean;
  showDiagnostic: boolean;
}) {
  const status = classifyPathStatus(path, zh ? "zh" : "en");
  const visual = linkKind(path.source.clusterId, path.destination.clusterId);
  const hidden = zh ? "已隐藏" : "Hidden";
  return (
    <article
      data-direction={direction}
      data-reverse={direction === "reverse" ? "present" : undefined}
    >
      <h3>
        {direction === "forward"
          ? zh
            ? "正向"
            : "Forward"
          : zh
            ? "反向"
            : "Reverse"}
        {" · "}
        {path.source.name} → {path.destination.name}
      </h3>
      <p>
        {visual === "tcp"
          ? zh
            ? "同集群有向 TCP"
            : "Same-cluster directed TCP"
          : zh
            ? "跨集群逻辑 SSH 中继"
            : "Cross-cluster logical SSH relay"}
        {" · "}
        {status.label}
      </p>
      <p>
        {zh ? "记录链路" : "Recorded transport"}
        {": "}
        {recordedTransportLabel(path.transport, zh)}
      </p>
      <div className="live-topo-metrics">
        <Metric
          label={zh ? "上行 / 下行" : "Up / Down"}
          value={showBusiness ? formatDirectionalRate(path.business) : hidden}
        />
        <Metric
          label="RTT P95"
          value={showDiagnostic ? formatRttMs(path.probe?.rttP95Ms) : hidden}
        />
        <Metric
          label={zh ? "无应答率" : "No Reply Rate"}
          value={showDiagnostic ? formatNoReplyRate(path.probe) : hidden}
        />
      </div>
    </article>
  );
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <span>{label}</span>
      <strong>{value}</strong>
    </div>
  );
}
