import { useEffect, useState } from "react";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { homeCaution } from "../components/RobotControls";
import { bilingual } from "../i18n";
import { desiredPoseView, robotPoseDesired } from "../lib/robotPose";
import type { ControlledRobot } from "../lib/robotPower.js";

const keysOf = (robots: ControlledRobot[]) => robots.map((robot) => robot.key).join();

// A switch shows what was asked of its robots until their Nodes report the same; for other robots it shows their report.
function useRequestedSwitch(robots: ControlledRobot[], reportedOn: (robot: ControlledRobot) => boolean) {
  const [pending, setPending] = useState(false);
  const [requested, setRequested] = useState<{ robotKeys: string; on: boolean }>();
  const robotKeys = keysOf(robots);
  const reported = robots.length > 0 && robots.every(reportedOn);
  const on = requested?.robotKeys === robotKeys ? requested.on : reported;
  useEffect(() => {
    if (requested && (requested.robotKeys !== robotKeys || requested.on === reported)) setRequested(undefined);
  }, [requested, robotKeys, reported]);
  return { on, pending, setPending, setRequested };
}

function confirmHome(robots: ControlledRobot[], zh: boolean) {
  const t = bilingual(zh);
  const label = t(
    `期望回位：${robots.length} 台`,
    `Want home: ${robots.length} robots`,
  );
  const names = robots.map((robot) => robot.node).join(t("、", ", "));
  const hint = t(
    "它们空闲时会自己回位，直到取消。",
    "They home by themselves whenever idle until this is turned off.",
  );
  return confirmInPage(`${label}\n\n${names}\n${hint}${homeCaution(zh)}`, label, zh, true);
}

export function useRobotFleetToggles({
  heldRobots,
  chosenEntries,
  nodesByKey,
  zh,
  load,
}: {
  heldRobots: ControlledRobot[];
  chosenEntries: ControlledRobot[];
  nodesByKey: Record<string, CRDNode>;
  zh: boolean;
  load: () => Promise<void>;
}) {
  const t = bilingual(zh);
  // The robots that refused, until the next press or a manual refresh; load() has its own error.
  const [error, setError] = useState("");

  const labelsOf = (robot: ControlledRobot) =>
    nodesByKey[robot.key]?.metadata?.labels ?? robot.labels;

  // Declarative desired call mute (rlark.io/robot-call-mute): applies to every held robot without selection.
  const mute = useRequestedSwitch(
    heldRobots,
    (robot) => labelsOf(robot)?.["rlark.io/robot-call-mute"] === "true",
  );
  // Declarative desired pose (rlark.io/robot-pose=home.<when>) for the chosen robots.
  const pose = useRequestedSwitch(chosenEntries, (robot) => {
    const labels = labelsOf(robot);
    return robotPoseDesired(labels) === "home" && labels?.["rlark.io/pose-state"] !== "released";
  });
  const notHome = chosenEntries.flatMap((robot) => {
    const powerNote =
      nodesByKey[robot.key]?.metadata?.annotations?.["rlark.io/power"] ?? robot.powerNote;
    const view = desiredPoseView(labelsOf(robot), powerNote, zh);
    return view && !view.home ? [`${robot.node}${t("：", ": ")}${view.text}`] : [];
  });

  const switchRobots = async (
    robots: ControlledRobot[],
    { setPending, setRequested }: ReturnType<typeof useRequestedSwitch>,
    on: boolean,
    write: (robot: ControlledRobot) => Promise<unknown>,
  ) => {
    setPending(true);
    setError("");
    setRequested({ robotKeys: keysOf(robots), on });
    const results = await Promise.allSettled(robots.map(write));
    const failed = results.flatMap((result, index) =>
      result.status === "rejected"
        ? [`${robots[index].node}: ${(result.reason as Error).message}`]
        : [],
    );
    setPending(false);
    void load();
    if (failed.length) {
      setRequested(undefined);
      setError(failed.join(t("；", "; ")));
    }
  };

  const muteCalls = () =>
    switchRobots(heldRobots, mute, !mute.on, (robot) =>
      stationsApi.setRobotCallMute(robot.node, robot.namespace, !mute.on),
    );

  const toggleDesiredPose = async () => {
    const home = !pose.on;
    if (home && !(await confirmHome(chosenEntries, zh))) return;
    await switchRobots(chosenEntries, pose, home, (robot) =>
      stationsApi.setRobotPose(robot.node, robot.namespace, home ? "home" : ""),
    );
  };

  return {
    error,
    setError,
    muting: mute.pending,
    callsMuted: mute.on,
    muteCalls,
    poseDesiredPending: pose.pending,
    poseDesiredHome: pose.on,
    notHome,
    toggleDesiredPose,
  };
}
