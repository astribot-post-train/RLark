import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError } from "../../../api";
import { clustersApi, nodesApi } from "../../../backend";
import type { ClusterSummary, CRDNode } from "../../../types";
import type { NetworkObservabilityScope } from "../../../utils/route";
import {
  inventoryFromRegistry,
  layoutRegistry,
  type AgentLinkState,
  type ManagementInventory,
} from "./model";
import "./live-topology.css";

interface RegistryTopologyViewProps {
  zh: boolean;
  scope: NetworkObservabilityScope;
  onScope: (scope: NetworkObservabilityScope) => void;
  onRetry: () => void;
}

type LoadState =
  | { status: "loading" }
  | { status: "denied"; code: 401 | 403 }
  | { status: "error"; message: string }
  | { status: "ready"; inventory: ManagementInventory };

export function RegistryTopologyView({
  zh,
  scope,
  onScope,
  onRetry,
}: RegistryTopologyViewProps) {
  const [reload, setReload] = useState(0);
  const [load, setLoad] = useState<LoadState>({ status: "loading" });
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const [scrollsSideways, setScrollsSideways] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setLoad({ status: "loading" });
    Promise.all([clustersApi.list<ClusterSummary>(), nodesApi.list()])
      .then(([clusters, nodes]) => {
        if (cancelled) return;
        setLoad({
          status: "ready",
          inventory: inventoryFromRegistry(
            clusters.map((cluster) => ({
              id: cluster.id,
              name: cluster.name || cluster.id,
              agentNamespace: cluster.agentNamespace,
              agentNamespaceConflict: cluster.agentNamespaceConflict,
              phase: cluster.phase,
            })),
            nodes.map((node) => ({
              uid: node.metadata?.uid,
              name: node.metadata?.name ?? "",
              namespace: node.metadata?.namespace,
              agentConnected: agentCondition(node),
            })),
          ),
        });
      })
      .catch((error: unknown) => {
        if (cancelled) return;
        const status = error instanceof ApiError ? error.status : null;
        if (status === 401 || status === 403) {
          setLoad({ status: "denied", code: status });
          return;
        }
        setLoad({
          status: "error",
          message: error instanceof Error ? error.message : String(error),
        });
      });
    return () => {
      cancelled = true;
    };
  }, [reload]);

  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === "visible") {
        setReload((value) => value + 1);
      }
    };
    document.addEventListener("visibilitychange", refresh);
    return () => document.removeEventListener("visibilitychange", refresh);
  }, []);

  const scene = useMemo(
    () => (load.status === "ready" ? layoutRegistry(load.inventory) : null),
    [load],
  );

  useEffect(() => {
    const element = scrollRef.current;
    if (!element) return;
    const measure = () =>
      setScrollsSideways(element.scrollWidth > element.clientWidth + 1);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [scene]);

  return (
    <section
      className="live-topo"
      data-view="registry"
      aria-label={zh ? "登记实体" : "Registered entities"}
    >
      <p className="registry-topo-note">
        {zh
          ? "管理关系：仅表示 Agent 登记，不含 RTT 或流量。"
          : "Management links only: Agent registration, no RTT or traffic."}
      </p>

      {load.status === "loading" && (
        <p className="netobs-empty-state">
          {zh
            ? "正在读取已登记的集群和节点…"
            : "Loading registered clusters and nodes…"}
        </p>
      )}

      {load.status === "denied" && (
        <div
          className="netobs-error-banner"
          role="alert"
          data-view="registry-denied"
        >
          <p>
            {zh
              ? `当前账号无权读取集群或节点（HTTP ${load.code}）。未绘制管理关系。`
              : `This account cannot read clusters or nodes (HTTP ${load.code}). No management links were drawn.`}
          </p>
        </div>
      )}

      {load.status === "error" && (
        <div className="netobs-error-banner" role="alert">
          <p>
            {zh
              ? "读取已登记集群或节点失败。"
              : "Could not read registered clusters or nodes."}{" "}
            {load.message}
          </p>
          <button
            type="button"
            className="netobs-btn"
            onClick={() => setReload((value) => value + 1)}
          >
            {zh ? "重试读取" : "Try Again"}
          </button>
        </div>
      )}

      {load.status === "ready" && scene && (
        <>
          {scrollsSideways && scene.groups.length > 0 && (
            <p className="registry-topo-scroll-hint" role="note">
              {zh
                ? "可横向滚动查看完整拓扑"
                : "Scroll sideways to see the full topology"}
            </p>
          )}
          {scene.groups.length === 0 ? (
            <p className="netobs-empty-state">
              {zh
                ? "当前账号下没有已登记的集群或节点。"
                : "No clusters or nodes are registered for this account."}
            </p>
          ) : (
            <div className="live-topo-scroll" ref={scrollRef}>
              <svg
                className="live-topo-svg"
                width={scene.width}
                height={scene.height}
                viewBox={`0 0 ${scene.width} ${scene.height}`}
                role="img"
                aria-label={
                  zh
                    ? "已登记集群与 Agent 管理关系，不是业务线路"
                    : "Registered clusters and Agent management relationships, not business paths"
                }
                data-label-font={scene.labelFont}
              >
                <rect
                  className="live-topo-relay"
                  x={scene.hub.x}
                  y={scene.hub.y}
                  width={scene.hub.width}
                  height={scene.hub.height}
                  rx="10"
                />
                <text
                  className="live-topo-relay-label"
                  x={scene.hub.x + scene.hub.width / 2}
                  y={scene.hub.y + 32}
                  textAnchor="middle"
                >
                  {zh ? "控制平面" : "Control plane"}
                </text>
                {scene.wires.map((wire) => (
                  <path
                    key={wire.groupId}
                    className="registry-topo-wire"
                    d={wire.d}
                    data-relation="management"
                  />
                ))}
                {scene.groups.map((group) => (
                  <g key={group.id}>
                    <rect
                      className={
                        "live-topo-cluster" +
                        (scope.cluster === group.id && !scope.node
                          ? " is-selected"
                          : "")
                      }
                      x={group.x}
                      y={group.y}
                      width={group.width}
                      height={group.height}
                      rx="12"
                      role="button"
                      tabIndex={0}
                      aria-label={group.name || group.id}
                      aria-pressed={scope.cluster === group.id && !scope.node}
                      onClick={() =>
                        onScope({
                          cluster: group.registered ? group.id : "",
                          node: "",
                        })
                      }
                      onKeyDown={(event) => {
                        if (event.key !== "Enter" && event.key !== " ") return;
                        event.preventDefault();
                        onScope({
                          cluster: group.registered ? group.id : "",
                          node: "",
                        });
                      }}
                    />
                    <text
                      className="live-topo-cluster-label"
                      x={group.x + 16}
                      y={group.y + 30}
                    >
                      <title>{group.name || group.id}</title>
                      {group.label ||
                        (zh ? "未匹配命名空间" : "Unmatched namespace")}
                    </text>
                    {group.nodes.map((node, index) => {
                      const agent = group.agents[index] ?? "unknown";
                      const cluster = group.registered ? group.id : "";
                      const selected =
                        Boolean(node.uid) &&
                        scope.cluster === cluster &&
                        scope.node === node.uid;
                      const compact = node.height < 44;
                      const select = () => {
                        if (node.uid) onScope({ cluster, node: node.uid });
                      };
                      return (
                        <g key={`${group.id}-${node.name}`}>
                          <rect
                            className={
                              "live-topo-node" +
                              (selected ? " is-selected" : "")
                            }
                            x={node.x}
                            y={node.y}
                            width={node.width}
                            height={node.height}
                            rx="8"
                            role={node.uid ? "button" : undefined}
                            tabIndex={node.uid ? 0 : undefined}
                            aria-pressed={node.uid ? selected : undefined}
                            aria-label={`${node.name} · ${agentLabel(agent, zh)}`}
                            onClick={(event) => {
                              event.stopPropagation();
                              select();
                            }}
                            onKeyDown={(event) => {
                              if (event.key !== "Enter" && event.key !== " ")
                                return;
                              event.preventDefault();
                              select();
                            }}
                          />
                          <text
                            className="live-topo-node-label"
                            x={node.x + 12}
                            y={node.y + (compact ? 12 : 22)}
                          >
                            <title>{node.name}</title>
                            {node.label}
                          </text>
                          <circle
                            className={"registry-agent-dot is-" + agent}
                            cx={node.x + 15}
                            cy={node.y + (compact ? node.height - 9 : 36)}
                            r="3.5"
                            aria-hidden="true"
                          />
                          <text
                            className={"registry-agent is-" + agent}
                            x={node.x + 24}
                            y={node.y + (compact ? node.height - 5 : 40)}
                          >
                            {agentLabel(agent, zh)}
                            {compact
                              ? ""
                              : zh
                                ? " · 暂无读数"
                                : " · No reading"}
                          </text>
                        </g>
                      );
                    })}
                  </g>
                ))}
              </svg>
            </div>
          )}
        </>
      )}

      <div className="netobs-actions-row">
        <button
          type="button"
          className="netobs-btn netobs-btn-primary"
          onClick={() => {
            setReload((value) => value + 1);
            onRetry();
          }}
        >
          {zh ? "重新检测观测接口" : "Check Observability Again"}
        </button>
      </div>
    </section>
  );
}

function agentCondition(node: CRDNode): string | undefined {
  return node.status?.conditions?.find(
    (condition) => condition.type === "AgentConnected",
  )?.status;
}

function agentLabel(agent: AgentLinkState, zh: boolean): string {
  if (agent === "connected") return zh ? "Agent 已连接" : "Agent connected";
  if (agent === "disconnected")
    return zh ? "Agent 未连接" : "Agent disconnected";
  return zh ? "Agent 未知" : "Agent unknown";
}
