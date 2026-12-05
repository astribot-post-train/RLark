import { useEffect, useState, useSyncExternalStore } from "react";
import { ApiError } from "../../api";
import { stationsApi } from "../api";
import { robotPoseView, type PoseAsk } from "../lib/robotPose";
import { robotPowerNote, type ControlledRobot } from "../lib/siteNodeDisplay";

const STOP_TIMEOUT_MS = 7000;

// What was asked of each robot last, by its key, from whichever of the page's buttons; replaced as a whole.
let asks: ReadonlyMap<string, PoseAsk> = new Map();
const listeners = new Set<() => void>();
// Each robot as the page showed it last: one chosen in a dialog may have reported something since.
const latest = new Map<string, ControlledRobot>();
const homesUnderWay = new Set<{
  robots: ControlledRobot[];
  abort: AbortController;
}>();

const readAsks = () => asks;
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};
const publish = (changed: [string, PoseAsk][]) => {
  asks = new Map([...asks, ...changed]);
  listeners.forEach((listener) => listener());
};

async function send(
  asked: ControlledRobot[],
  action: "home" | "stop",
  signal: AbortSignal,
) {
  const robots = asked.map((robot) => latest.get(robot.key) ?? robot);
  const sent = robots.map((robot): PoseAsk => ({
    action,
    status: 0,
    reason: "",
    reportedAt: robotPowerNote(robot.powerNote).pose?.at,
    moving: Boolean(
      robotPoseView(robot, asks.get(robot.key), Date.now(), false)?.moving,
    ),
    at: Date.now(),
  }));
  publish(robots.map((robot, index) => [robot.key, sent[index]]));
  const answers = await stationsApi
    .robotPose(
      robots.map((robot) => ({ namespace: robot.namespace, name: robot.node })),
      action,
      signal,
    )
    // Without an answer a robot may have been told to start, and may not have been told to stop.
    .catch((error) =>
      robots.map(() => ({
        status:
          error instanceof ApiError && error.status < 500
            ? error.status
            : action === "home"
              ? 504
              : 502,
        reason: (error as Error).message,
      })),
    );
  // What was asked of a robot meanwhile stands.
  publish(
    robots.flatMap((robot, index): [string, PoseAsk][] =>
      asks.get(robot.key) === sent[index]
        ? [
            [
              robot.key,
              {
                ...sent[index],
                status: answers[index].status,
                reason: answers[index].reason,
              },
            ],
          ]
        : [],
    ),
  );
}

export async function askHome(robots: ControlledRobot[]) {
  const home = { robots, abort: new AbortController() };
  homesUnderWay.add(home);
  await send(robots, "home", home.abort.signal);
  homesUnderWay.delete(home);
}

// Home requests on their way are given up first, so that they start no robot any more.
export async function askStop(robots: ControlledRobot[]) {
  const keys = new Set(robots.map((robot) => robot.key));
  for (const home of homesUnderWay)
    if (home.robots.some((robot) => keys.has(robot.key))) home.abort.abort();
  await send(robots, "stop", AbortSignal.timeout(STOP_TIMEOUT_MS));
}

// What the page says of each robot's home movement, in their order; looked at anew every second while one moves.
export function usePoseViews(robots: ControlledRobot[], zh: boolean) {
  const current = useSyncExternalStore(subscribe, readAsks);
  const [, look] = useState(0);
  for (const robot of robots) latest.set(robot.key, robot);
  const views = robots.map((robot) =>
    robotPoseView(robot, current.get(robot.key), Date.now(), zh),
  );
  const moving = views.some((view) => view?.moving);
  useEffect(() => {
    if (!moving) return;
    const timer = window.setInterval(() => look((count) => count + 1), 1000);
    return () => window.clearInterval(timer);
  }, [moving]);
  return views;
}
