import type { CRDNode } from "../../types.js";
import type { FleetStation } from "./stationFleet.js";
import { keyOf } from "./stationKeys.js";

// A robot the controls act on: its RLark Node and the labels its power service reports on it.
export interface ControlledRobot {
  key: string;
  node: string;
  namespace: string;
  labels?: Record<string, string>;
  // Its annotation rlark.io/power.
  powerNote?: string;
}

const robotNamed = (
  metadata: Pick<CRDNode["metadata"], "namespace" | "name">,
  labels: Record<string, string> | undefined,
  annotations: Record<string, string> | undefined,
): ControlledRobot => ({
  key: keyOf({ metadata }),
  node: metadata.name,
  namespace: metadata.namespace ?? "",
  labels,
  powerNote: annotations?.["rlark.io/power"],
});

// A robot's RLark Node as the robot controls take it.
export const controlledRobot = ({ metadata }: CRDNode) =>
  robotNamed(metadata, metadata.labels, metadata.annotations);

// A robot of the station list as the robot controls take it.
export const robotOf = ({ metadata, labels, annotations }: FleetStation) =>
  robotNamed(metadata, labels, annotations);
