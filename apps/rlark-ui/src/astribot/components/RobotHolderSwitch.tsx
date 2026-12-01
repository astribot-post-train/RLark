import { useEffect, useState } from "react";
import type { CRDNode } from "../../types";
import { machinesApi, stationsApi } from "../api";
import { nodeLabel } from "../lib/displayName";
import { robotHolderConfirm, robotHolderState, type RobotHolder } from "../lib/robotHolder";
import type { Machine } from "../lib/siteNodeDisplay";
import "./robotHolder.css";

// The robots' Machines by node name, read while the page shows robots that pass between their vendor and RLark. Only
// an administrator may read them: another sees who holds each robot now, from its Node.
export function useHolderMachines(enabled: boolean): Record<string, Machine> {
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  useEffect(() => {
    if (!enabled) return;
    const abort = new AbortController();
    const read = () => machinesApi.list("", abort.signal).then(
      (list) => setMachines(Object.fromEntries(list.items.filter((machine) => machine.node_name && machine.holder).map((machine) => [machine.node_name!, machine]))),
      () => undefined,
    );
    void read();
    const timer = window.setInterval(read, 5000);
    return () => { abort.abort(); window.clearInterval(timer); };
  }, [enabled]);
  return machines;
}

async function change(nodes: CRDNode[], holder: RobotHolder, zh: boolean): Promise<string> {
  if (!nodes.length || !window.confirm(robotHolderConfirm(nodes.map(nodeLabel), holder, zh))) return "";
  const results = await Promise.allSettled(nodes.map((node) => stationsApi.setRobotHolder(node.metadata.name, node.metadata.namespace ?? "", holder)));
  return results.flatMap((result, i) => result.status === "rejected" ? [`${nodeLabel(nodes[i])}: ${(result.reason as Error).message}`] : []).join(zh ? "；" : "; ");
}

// One robot's slider: to the right RLark holds it, to the left its vendor does.
export function RobotHolderSwitch({ node, machine, zh }: { node: CRDNode; machine?: Machine; zh: boolean }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const state = robotHolderState(node, machine, zh);
  if (!state) return null;
  const right = state.desired === "rlark";
  const press = async () => {
    setPending(true);
    // A change that stopped is asked for again; the other way is a press more.
    setError(await change([node], state.phase === "stopped" ? (window.confirm(zh ? `${state.text}\n\n确定：再试一次。取消：改回另一边。` : `${state.text}\n\nOK: try again. Cancel: the other way.`) ? state.desired : right ? "vendor" : "rlark") : right ? "vendor" : "rlark", zh));
    setPending(false);
  };
  return (
    <span className="robot-holder" onClick={(event) => event.stopPropagation()}>
      <button type="button" role="switch" aria-checked={right} aria-label={zh ? "RLark 接管" : "RLark holds the robot"} title={right ? (zh ? "滑回左边：归还厂商" : "Slide left: return to the vendor") : (zh ? "滑到右边：RLark 接管" : "Slide right: RLark takes over")}
        className={`robot-holder-switch is-${state.phase}`} disabled={pending || state.phase === "changing"} onClick={() => void press()}><i /></button>
      <span className={`robot-holder-text is-${state.phase}`} title={error || state.text}>{error || state.text}</span>
    </span>
  );
}

// The same for the chosen robots of a list.
export function RobotHolderBatch({ nodes, zh }: { nodes: CRDNode[]; zh: boolean }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const press = async (holder: RobotHolder) => {
    setPending(true);
    setError(await change(nodes.filter((node) => node.metadata.labels?.["rlark.io/robot-holder"] !== holder), holder, zh));
    setPending(false);
  };
  return (
    <div className="robot-controls" role="group" aria-label={zh ? "机器人归属" : "Who holds the robots"}>
      <span>{zh ? `归属：已选 ${nodes.length} 台` : `Holder: ${nodes.length} chosen`}</span>
      <button type="button" className="secondary-button" disabled={pending || !nodes.some((node) => node.metadata.labels?.["rlark.io/robot-holder"] === "vendor")} onClick={() => void press("rlark")}>{zh ? "RLark 接管" : "RLark takes over"}</button>
      <button type="button" className="secondary-button" disabled={pending || !nodes.some((node) => node.metadata.labels?.["rlark.io/robot-holder"] === "rlark")} onClick={() => void press("vendor")}>{zh ? "归还厂商" : "Return to vendor"}</button>
      {error && <small role="alert">{error}</small>}
    </div>
  );
}
