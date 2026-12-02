import { useEffect, useState } from "react";
import type { CRDNode } from "../../types";
import { machinesApi, stationsApi } from "../api";
import { nodeLabel } from "../lib/displayName";
import { machineLANAddresses } from "../lib/machineLAN";
import { robotHolderConfirm, robotHolderState, type RobotHolder } from "../lib/robotHolder";
import type { Machine } from "../lib/siteNodeDisplay";
import { ConfirmDialog } from "./ConfirmDialog";
import "./robotHolder.css";

// The robots' Machines by node name, read while the page shows robots that pass between their vendor and RLark. Only
// an administrator may read them: another sees who holds each robot now, from its Node.
export function useHolderMachines(enabled: boolean): Record<string, Machine> {
  return useRobotMachines(enabled).machines;
}

export function useRobotMachines(enabled: boolean, includeLAN = false) {
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  const [lan, setLAN] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!enabled) return;
    const abort = new AbortController();
    const read = () => machinesApi.list("", abort.signal).then(
      // A machine that reads as before stays the same object: what shows it is not drawn again.
      (list) => {
        if (abort.signal.aborted) return;
        if (includeLAN) {
          const next = machineLANAddresses(list.items);
          setLAN((current) => {
            const keys = Object.keys(next);
            return keys.length === Object.keys(current).length && keys.every((key) => next[key] === current[key]) ? current : next;
          });
        }
        setMachines((current) => {
          const next = Object.fromEntries(list.items.filter((machine) => machine.node_name && machine.holder).map((machine) => {
            const before = current[machine.node_name!];
            return [machine.node_name!, before && JSON.stringify(before) === JSON.stringify(machine) ? before : machine];
          }));
          const names = Object.keys(next);
          return names.length === Object.keys(current).length && names.every((name) => next[name] === current[name]) ? current : next;
        });
      },
      () => undefined,
    );
    void read();
    const timer = window.setInterval(read, 5000);
    return () => { abort.abort(); window.clearInterval(timer); };
  }, [enabled, includeLAN]);
  return { machines, lan };
}

async function change(nodes: CRDNode[], holder: RobotHolder, zh: boolean): Promise<string> {
  const results = await Promise.allSettled(nodes.map((node) => stationsApi.setRobotHolder(node.metadata.name, node.metadata.namespace ?? "", holder)));
  return results.flatMap((result, i) => result.status === "rejected" ? [`${nodeLabel(nodes[i])}: ${(result.reason as Error).message}`] : []).join(zh ? "；" : "; ");
}

function HolderConfirm({ nodes, holder, zh, onAnswer }: { nodes: CRDNode[]; holder: RobotHolder; zh: boolean; onAnswer: (yes: boolean) => void }) {
  return <ConfirmDialog text={robotHolderConfirm(nodes.map(nodeLabel), holder, zh)} zh={zh} onAnswer={onAnswer}
    yes={holder === "rlark" ? (zh ? "接管" : "Take over") : (zh ? "归还" : "Return")} />;
}

// One robot's slider: to the right RLark holds it, to the left its vendor does.
export function RobotHolderSwitch({ node, machine, zh }: { node: CRDNode; machine?: Machine; zh: boolean }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [asking, setAsking] = useState<RobotHolder>();
  const state = robotHolderState(node, machine, zh);
  if (!state) return null;
  const right = state.desired === "rlark";
  const press = async (holder: RobotHolder) => {
    setAsking(undefined);
    setPending(true);
    setError(await change([node], holder, zh));
    setPending(false);
  };
  return (
    <span className="robot-holder" onClick={(event) => event.stopPropagation()}>
      <button type="button" role="switch" aria-checked={right} aria-label={zh ? "RLark 接管" : "RLark holds the robot"} title={right ? (zh ? "滑回左边：归还厂商" : "Slide left: return to the vendor") : (zh ? "滑到右边：RLark 接管" : "Slide right: RLark takes over")}
        className={`robot-holder-switch is-${state.phase}`} disabled={pending || state.phase === "changing"} onClick={() => setAsking(right ? "vendor" : "rlark")}><i /></button>
      <span className={`robot-holder-text is-${state.phase}`} title={error || state.text}>{error || state.text}</span>
      {state.phase === "stopped" && <button type="button" className="secondary-button robot-holder-retry" disabled={pending} onClick={() => setAsking(state.desired)}>{zh ? "重试" : "Retry"}</button>}
      {asking && <HolderConfirm nodes={[node]} holder={asking} zh={zh} onAnswer={(yes) => yes ? void press(asking) : setAsking(undefined)} />}
    </span>
  );
}

// The robots of a list that pass between their vendor and RLark, all or the chosen ones at once: the same bar on every
// page that lists nodes. nodes are those the page shows, chosen their keys (namespace/name).
export function RobotHolderBar({ nodes, chosen, onChoose, zh }: { nodes: CRDNode[]; chosen: ReadonlySet<string>; onChoose: (keys: string[], on: boolean) => void; zh: boolean }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [sent, setSent] = useState("");
  const [asking, setAsking] = useState<RobotHolder>();
  const robots = nodes.filter((node) => node.metadata.labels?.["rlark.io/robot-holder"]);
  const keyOf = (node: CRDNode) => `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
  const picked = robots.filter((node) => chosen.has(keyOf(node)));
  if (!robots.length) return null;
  const press = async (holder: RobotHolder) => {
    setAsking(undefined);
    setPending(true);
    setSent("");
    const failed = await change(picked, holder, zh);
    setError(failed);
    setSent(failed ? "" : holder === "rlark" ? (zh ? `已对 ${picked.length} 台发出接管` : `Takeover of ${picked.length} asked`) : (zh ? `已对 ${picked.length} 台发出归还` : `Return of ${picked.length} asked`));
    setPending(false);
  };
  return (
    <div className="robot-controls" role="group" aria-label={zh ? "机器人归属" : "Who holds the robots"}>
      <span>{zh ? `归属：已选 ${picked.length} / ${robots.length} 台` : `Robots' holder: ${picked.length} of ${robots.length} chosen`}</span>
      <button type="button" className="secondary-button" onClick={() => onChoose(robots.map(keyOf), picked.length < robots.length)}>{picked.length < robots.length ? (zh ? "全选机器人" : "Choose all robots") : (zh ? "取消全选" : "Choose none")}</button>
      <button type="button" className="secondary-button" disabled={pending || !picked.length} onClick={() => setAsking("rlark")}>{zh ? "RLark 接管" : "RLark takes over"}</button>
      <button type="button" className="secondary-button" disabled={pending || !picked.length} onClick={() => setAsking("vendor")}>{zh ? "归还厂商" : "Return to vendor"}</button>
      {error ? <small role="alert">{error}</small> : sent && <small role="status" title={sent}>{sent}</small>}
      {asking && <HolderConfirm nodes={picked} holder={asking} zh={zh} onAnswer={(yes) => yes ? void press(asking) : setAsking(undefined)} />}
    </div>
  );
}
