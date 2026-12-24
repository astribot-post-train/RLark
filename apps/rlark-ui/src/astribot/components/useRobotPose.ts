import { useEffect, useState, useSyncExternalStore } from "react";
import { ApiError } from "../../api";
import { stationsApi } from "../api";
import type { ControlledRobot } from "../lib/controlledRobot";
import { poseMark, robotPoseView, type PoseAsk } from "../lib/robotPose";
import { robotPowerNote } from "../lib/robotPowerNote";

const STOP_TIMEOUT_MS = 7000;

// What was asked of each robot last, by its key, from whichever of the page's buttons; replaced as a whole.
let asks: ReadonlyMap<string, PoseAsk> = new Map();
const listeners = new Set<() => void>();
// Each robot as the page showed it last: one chosen in a dialog may have reported something since.
const latest = new Map<string, ControlledRobot>();
// Each robot's pose mark and when the page first saw it: from then on nothing new was heard of the robot.
const heard = new Map<string, { mark: string; at: number }>();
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

// What the page says of a robot now.
function viewNow(robot: ControlledRobot, ask: PoseAsk | undefined, zh: boolean) {
  const now = Date.now();
  const mark = poseMark(robot, ask);
  if (heard.get(robot.key)?.mark !== mark) heard.set(robot.key, { mark, at: now });
  return robotPoseView(robot, ask, heard.get(robot.key)!.at, now, zh);
}

// Without an answer a robot may have been told to start, and may not have been told to stop.
function unansweredStatus(error: unknown, action: PoseAsk["action"]): number {
  if (error instanceof ApiError && error.status < 500) return error.status;
  return action === "home" ? 504 : 502;
}

async function send(asked: ControlledRobot[], action: PoseAsk["action"], signal: AbortSignal) {
  const robots = asked.map((robot) => latest.get(robot.key) ?? robot);
  const sent = robots.map((robot): PoseAsk => ({
    action,
    status: 0,
    reason: "",
    reportedAt: robotPowerNote(robot.powerNote).pose?.at,
    moving: Boolean(viewNow(robot, asks.get(robot.key), false)?.moving),
    at: Date.now(),
  }));
  publish(robots.map((robot, index) => [robot.key, sent[index]]));
  const answers = await stationsApi
    .robotPose(
      robots.map((robot) => ({ namespace: robot.namespace, name: robot.node })),
      action,
      signal,
    )
    .catch((error) =>
      robots.map(() => ({ status: unansweredStatus(error, action), reason: (error as Error).message })),
    );
  const answered = robots.map(({ key }, index): [string, PoseAsk] => {
    const { status, reason } = answers[index];
    return [key, { ...sent[index], status, reason }];
  });
  // What was asked of a robot meanwhile stands.
  publish(answered.filter(([key], index) => asks.get(key) === sent[index]));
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
  for (const home of homesUnderWay) if (home.robots.some((robot) => keys.has(robot.key))) home.abort.abort();
  await send(robots, "stop", AbortSignal.timeout(STOP_TIMEOUT_MS));
}

// What the page says of each robot's home movement, in their order; looked at anew every second while one moves.
export function usePoseViews(robots: ControlledRobot[], zh: boolean) {
  const current = useSyncExternalStore(subscribe, readAsks);
  const [, look] = useState(0);
  for (const robot of robots) latest.set(robot.key, robot);
  const views = robots.map((robot) => viewNow(robot, current.get(robot.key), zh));
  const moving = views.some((view) => view?.moving);
  useEffect(() => {
    if (!moving) return;
    const timer = window.setInterval(() => look((count) => count + 1), 1000);
    return () => window.clearInterval(timer);
  }, [moving]);
  return views;
}
