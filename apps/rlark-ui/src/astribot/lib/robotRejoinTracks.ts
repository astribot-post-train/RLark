// The rejoins this page waits for, one per robot, kept over a reload.
import { parseJSON } from "./parseJSON.js";
import type { RobotRejoinTrack } from "./robotRejoinTask.js";

const STORAGE_KEY = "rlark.robot-rejoin.v1";

// The page alone writes these records, each for a rejoin the Gateway accepted; an unreadable value starts afresh.
export function readRejoinTracks(storage: Pick<Storage, "getItem">): RobotRejoinTrack[] {
  return parseJSON(storage.getItem(STORAGE_KEY), []);
}

type TrackStorage = Pick<Storage, "getItem" | "setItem">;

const tracksWithout = (storage: TrackStorage, clusterID: string, nodeName: string) =>
  readRejoinTracks(storage).filter((track) => track.clusterID !== clusterID || track.nodeName !== nodeName);

export function writeRejoinTrack(storage: TrackStorage, track: RobotRejoinTrack): void {
  storage.setItem(STORAGE_KEY, JSON.stringify([...tracksWithout(storage, track.clusterID, track.nodeName), track]));
}

export function removeRejoinTrack(storage: TrackStorage, clusterID: string, nodeName: string): void {
  storage.setItem(STORAGE_KEY, JSON.stringify(tracksWithout(storage, clusterID, nodeName)));
}
