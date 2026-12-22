import type { RobotRejoinObservation } from "./robotRejoinTask.js";

// The line each robot's card draws of its rejoin. A stage is published here, not through the page's state: one card
// subscribes to its own key and draws alone.
const observations = new Map<string, RobotRejoinObservation>();
const listeners = new Map<string, Set<() => void>>();

const notify = (key: string) => [...(listeners.get(key) ?? [])].forEach((listener) => listener());

export function readRejoinObservation(key: string): RobotRejoinObservation | undefined {
  return observations.get(key);
}

export function subscribeRejoinObservation(key: string, listener: () => void): () => void {
  const targets = listeners.get(key) ?? new Set();
  listeners.set(key, targets.add(listener));
  return () => {
    targets.delete(listener);
  };
}

const sameLine = (a: RobotRejoinObservation | undefined, b: RobotRejoinObservation | undefined) =>
  a?.phase === b?.phase && a?.text === b?.text && a?.title === b?.title && a?.alert === b?.alert;

export function publishRejoinObservation(key: string, observation: RobotRejoinObservation | undefined): void {
  if (sameLine(observations.get(key), observation)) return;
  if (observation) observations.set(key, observation);
  else observations.delete(key);
  notify(key);
}

export function clearRejoinObservations(): void {
  const keys = [...observations.keys()];
  observations.clear();
  keys.forEach(notify);
}
