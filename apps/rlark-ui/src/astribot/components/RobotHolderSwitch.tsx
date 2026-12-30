import { useCallback, useEffect, useState } from "react";
import { stationsApi } from "../api";
import { nodeLabel } from "../lib/displayName";
import {
  hasHolder,
  returnsOffline,
  robotHolderConfirm,
  robotHolderRefusal,
  robotHolderState,
  robotOfflineReturnConfirm,
  type HolderNode,
  type RobotHolder,
} from "../lib/robotHolder";
import type { Machine } from "../lib/machine";
import { ConfirmDialog } from "./ConfirmDialog";
import { bilingual } from "../i18n";
import { keyOf } from "../lib/stationKeys";
import "./robotHolder.css";

// Asks every node's holder change at once and keeps the press's receipt: the refusals, or what was sent.
function useHolderChange(zh: boolean) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [sent, setSent] = useState("");
  const [asking, setAsking] = useState<RobotHolder>();
  const press = async (nodes: HolderNode[], holder: RobotHolder, sentText: string, offline = false) => {
    setAsking(undefined);
    setPending(true);
    setSent("");
    const results = await Promise.allSettled(
      nodes.map((node) => stationsApi.setRobotHolder(node.metadata.name, node.metadata.namespace!, holder, offline)),
    );
    const failed = results
      .flatMap((result, i) =>
        result.status === "rejected" ? [`${nodeLabel(nodes[i])}: ${robotHolderRefusal(result.reason as Error, zh)}`] : [])
      .join(bilingual(zh)("；", "; "));
    setError(failed);
    setSent(failed ? "" : sentText);
    setPending(false);
  };
  const clear = useCallback(() => {
    setError("");
    setSent("");
  }, []);
  return { pending, error, receipt: error || sent, asking, setAsking, press, clear };
}

function HolderConfirm({ nodes, holder, zh, onAnswer }: {
  nodes: HolderNode[];
  holder: RobotHolder;
  zh: boolean;
  onAnswer: (yes: boolean) => void;
}) {
  const t = bilingual(zh);
  return (
    <ConfirmDialog
      text={robotHolderConfirm(nodes.map(nodeLabel), holder, zh)}
      zh={zh}
      onAnswer={onAnswer}
      yes={holder === "rlark" ? t("接管", "Take over") : t("归还", "Return")}
    />
  );
}

// One robot's slider: to the right RLark holds it, to the left its vendor does.
export function RobotHolderSwitch({ node, machine, zh }: { node: HolderNode; machine?: Machine; zh: boolean }) {
  const { pending, error, receipt, asking, setAsking, press, clear } = useHolderChange(zh);
  const [askingOffline, setAskingOffline] = useState(false);
  const state = robotHolderState(node, machine, zh);
  // The receipt stands until the robot's own state moves: from then on that is what the row says. A retry may stop
  // again for the same reason between two reads, which only its new operation tells.
  useEffect(clear, [clear, state?.text, machine?.operation]);
  if (!state) return null;
  const t = bilingual(zh);
  const right = state.desired === "rlark";
  const pressOne = (holder: RobotHolder, offline = false) => {
    setAskingOffline(false);
    return press([node], holder, holder === "rlark" ? t("已发出接管", "Takeover sent") : t("已发出归还", "Return sent"), offline);
  };
  return (
    <span className="robot-holder" onClick={(event) => event.stopPropagation()}>
      <button
        type="button"
        role="switch"
        aria-checked={right}
        aria-label={t("AstriGuard 接管", "AstriGuard holds the robot")}
        title={right ? t("滑回左边：归还厂商", "Slide left: return to the vendor") : t("滑到右边：AstriGuard 接管", "Slide right: AstriGuard takes over")}
        className={`robot-holder-switch is-${state.phase}`}
        disabled={pending || state.phase === "changing"}
        onClick={() => setAsking(right ? "vendor" : "rlark")}
      >
        <i />
      </button>
      <span className={`robot-holder-text is-${state.phase}`} role={error ? "alert" : "status"} title={receipt || state.text}>
        {receipt || state.text}
      </span>
      {state.phase === "stopped" && (
        <button type="button" className="secondary-button robot-holder-retry" disabled={pending} onClick={() => setAsking(state.desired)}>
          {t("重试", "Retry")}
        </button>
      )}
      {state.phase === "stopped" && returnsOffline(machine) && (
        <button type="button" className="secondary-button robot-holder-retry" disabled={pending} onClick={() => setAskingOffline(true)}>
          {t("离线归还", "Return offline")}
        </button>
      )}
      {state.holder === "vendor" && state.phase === "settled" && (
        <button
          type="button"
          className="secondary-button robot-holder-takeover"
          disabled={pending}
          onClick={() => setAsking("rlark")}
        >
          {t("拉回", "Take back")}
        </button>
      )}
      {askingOffline && (
        <ConfirmDialog
          text={robotOfflineReturnConfirm(nodeLabel(node), zh)}
          zh={zh}
          onAnswer={(yes) => (yes ? void pressOne("vendor", true) : setAskingOffline(false))}
          yes={t("离线归还", "Return offline")}
        />
      )}
      {asking && (
        <HolderConfirm nodes={[node]} holder={asking} zh={zh} onAnswer={(yes) => (yes ? void pressOne(asking) : setAsking(undefined))} />
      )}
    </span>
  );
}

// The robots of a list that pass between their vendor and RLark, all or the chosen ones at once: the same bar on every
// page that lists nodes. nodes are those the page shows, chosen their keys (namespace/name).
export function RobotHolderBar({ nodes, chosen, onChoose, zh }: {
  nodes: HolderNode[];
  chosen: ReadonlySet<string>;
  onChoose: (keys: string[], on: boolean) => void;
  zh: boolean;
}) {
  const { pending, error, receipt, asking, setAsking, press } = useHolderChange(zh);
  const robots = nodes.filter((node) => hasHolder(node.metadata.labels));
  const picked = robots.filter((node) => chosen.has(keyOf(node)));
  if (!robots.length) return null;
  const t = bilingual(zh);
  const all = picked.length === robots.length;
  const pressPicked = (holder: RobotHolder) =>
    press(picked, holder, holder === "rlark"
      ? t(`已对 ${picked.length} 台发出接管`, `Takeover of ${picked.length} asked`)
      : t(`已对 ${picked.length} 台发出归还`, `Return of ${picked.length} asked`));
  return (
    <div className="robot-controls" role="group" aria-label={t("机器人归属", "Who holds the robots")}>
      <span>
        {picked.length
          ? t(`归属：已选 ${picked.length} / ${robots.length} 台`, `Robots' holder: ${picked.length} of ${robots.length} chosen`)
          : t(`归属：先勾选机器人（共 ${robots.length} 台）`, `Robots' holder: choose robots first (${robots.length})`)}
      </span>
      <button type="button" className="secondary-button" onClick={() => onChoose(robots.map(keyOf), !all)}>
        {all ? t("取消全选", "Choose none") : t("全选机器人", "Choose all robots")}
      </button>
      <button type="button" className="secondary-button" disabled={pending || !picked.length} onClick={() => setAsking("rlark")}>
        {t("AstriGuard 接管", "AstriGuard takes over")}
      </button>
      <button type="button" className="secondary-button" disabled={pending || !picked.length} onClick={() => setAsking("vendor")}>
        {t("归还厂商", "Return to vendor")}
      </button>
      {receipt && <small role={error ? "alert" : "status"} title={receipt}>{receipt}</small>}
      {asking && (
        <HolderConfirm nodes={picked} holder={asking} zh={zh} onAnswer={(yes) => (yes ? void pressPicked(asking) : setAsking(undefined))} />
      )}
    </div>
  );
}
