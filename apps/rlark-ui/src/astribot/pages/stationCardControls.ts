import { bilingual } from "../i18n";
import { outstandingRestart, restartPhaseLabel, type NodeRestartOutstanding } from "../lib/nodeRestart";
import { rejoinBusy, rejoinObservation } from "../lib/robotRejoinTask";
import { machineModel } from "../lib/siteNodeDisplay";
import { stationPhase } from "../lib/stationDisplay";
import type { StationRestart } from "./StationTileActions";
import type { StationRejoinControl } from "./StationTileRecovery";
import type { StationView } from "./stationView";
import type { StationActions } from "./useStationsPage";

function blockedRestartText({ request, phase, why }: NodeRestartOutstanding, zh: boolean) {
  const t = bilingual(zh);
  const phaseText = restartPhaseLabel(phase, zh);
  const reason = why && t(`：${why}`, `: ${why}`);
  return t(
    `节点上已有未完成的重启请求 ${request}（${phaseText}）${reason}。等它结束后再提交新的请求。`,
    `The Node already carries an unfinished restart request ${request} (${phaseText})${reason}. Wait for it to finish before asking again.`,
  );
}

// Only an S1U has a whole-machine restart: the tuner that acts on the request is its Addon's.
export function restartControl(
  { item, key, labels, restartObservation: observation, zh }: StationView,
  { restart, restartPress }: StationActions,
): StationRestart | undefined {
  const isS1U = machineModel(labels).toLowerCase() === "s1u";
  if (item.spec.retired || !isS1U) return undefined;

  const request = restart.requests[key];
  // A request of this page speaks for itself; one that another page wrote blocks a second.
  const outstanding = request ? undefined : outstandingRestart(observation);
  const beingSent = request
    ? request.phase === "sending"
    : restart.activeLabel === item.metadata.name;
  return {
    available: stationPhase(item) === "Bound",
    pending: restart.pending && beingSent,
    blocked: outstanding && blockedRestartText(outstanding, zh),
    request,
    outstanding,
    observation,
    start: () => void restartPress(item),
  };
}

export function rejoinControl({ item, key, zh }: StationView, actions: StationActions): StationRejoinControl {
  const task = actions.rejoinTasks[key];
  return {
    liveKey: key,
    notice: actions.rejoinNotice[key],
    pending: rejoinBusy(task),
    task: task && rejoinObservation(task, zh),
    reason: bilingual(zh)(
      "已入网的机器人按原 Machine 与 NodeClass 配置提交重接，不输入 SSH 口令。其他情况只说明原因并给出人工入口，不会新建记录。",
      "A robot that already joined submits a rejoin with its Machine and NodeClass configuration, and no SSH password. Any other case only explains why and offers the manual entry. No record is created.",
    ),
    press: () => actions.submitRobotRejoin(item, key),
    manual: () => actions.manualRobotRejoin(item),
  };
}
