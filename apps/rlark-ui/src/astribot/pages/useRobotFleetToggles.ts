import { useEffect, useState } from "react";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { homeCaution } from "../components/RobotControls";
import { bilingual } from "../i18n";
import { desiredPoseView, robotPoseDesired, robotPoseState } from "../lib/robotPose";
import type { ControlledRobot } from "../lib/controlledRobot.js";

interface SwitchContext {
  zh: boolean;
  setError: (message: string) => void;
  load: () => Promise<void>;
}

// A switch shows what was asked of its robots until their Nodes report the same; for other robots it shows their report.
function useRobotSwitch(
  robots: ControlledRobot[],
  reportedOn: (robot: ControlledRobot) => boolean,
  { zh, setError, load }: SwitchContext,
) {
  const [pending, setPending] = useState(false);
  const [requested, setRequested] = useState<{ robotKeys: string; on: boolean }>();
  const robotKeys = robots.map((robot) => robot.key).join();
  const reported = robots.length > 0 && robots.every(reportedOn);
  const on = requested?.robotKeys === robotKeys ? requested.on : reported;
  useEffect(() => {
    if (requested && (requested.robotKeys !== robotKeys || requested.on === reported)) setRequested(undefined);
  }, [requested, robotKeys, reported]);

  const turn = async (wanted: boolean, write: (robot: ControlledRobot) => Promise<unknown>) => {
    setPending(true);
    setError("");
    setRequested({ robotKeys, on: wanted });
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
      setError(failed.join(bilingual(zh)("；", "; ")));
    }
  };
  return { on, pending, turn };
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

type useRobotFleetTogglesProps = {
  heldRobots: ControlledRobot[];
  chosenEntries: ControlledRobot[];
  nodesByKey: Record<string, CRDNode>;
  zh: boolean;
  load: () => Promise<void>;
};

export function useRobotFleetToggles({
  heldRobots,
  chosenEntries,
  nodesByKey,
  zh,
  load,
}: useRobotFleetTogglesProps) {
  // The robots that refused, until the next press or a manual refresh; load() has its own error.
  const [error, setError] = useState("");
  const context = { zh, setError, load };

  // The Node's own labels first: the fleet's also merge reports in which a label just removed still shows.
  const labelsOf = (robot: ControlledRobot) =>
    nodesByKey[robot.key]?.metadata.labels ?? robot.labels;

  // Declarative desired call mute (rlark.io/robot-call-mute): applies to every held robot without selection.
  const mute = useRobotSwitch(
    heldRobots,
    (robot) => labelsOf(robot)?.["rlark.io/robot-call-mute"] === "true",
    context,
  );
  const muteCalls = () =>
    mute.turn(!mute.on, (robot) =>
      stationsApi.setRobotCallMute(robot.node, robot.namespace, !mute.on),
    );

  // Declarative desired pose (rlark.io/robot-pose=home.<when>) for the chosen robots.
  const wantedHome = (robot: ControlledRobot) => {
    const labels = labelsOf(robot);
    return robotPoseDesired(labels) === "home" && robotPoseState(labels) !== "released";
  };
  const pose = useRobotSwitch(chosenEntries, wantedHome, context);
  const toggleDesiredPose = async () => {
    const home = !pose.on;
    if (home && !(await confirmHome(chosenEntries, zh))) return;
    await pose.turn(home, (robot) =>
      stationsApi.setRobotPose(robot.node, robot.namespace, home ? "home" : ""),
    );
  };
  const notHome = chosenEntries.flatMap((robot) => {
    const view = desiredPoseView(labelsOf(robot), robot.powerNote, zh);
    return view && !view.home ? [`${robot.node}${bilingual(zh)("：", ": ")}${view.text}`] : [];
  });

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
