import { nodeClassModel, type NodeClasses } from "./nodeClass.js";
import { parseLabelLines, parseTaintLines, robotIDOfNode, robotTaint } from "./siteNodeDisplay.js";

export type JoinCodeForm = {
  nodeName: string;
  kind: "Robot" | "Server";
  site: string;
  ttl: number;
  public: boolean;
  robotID: string;
  robotModel: string;
  nodeClass: string;
  // As typed; undefined until then, and a robot shows and sends its default ones.
  labels?: string;
  taints?: string;
  address: string;
  uplink: string;
};

export const newJoinCodeForm: JoinCodeForm = {
  nodeName: "",
  kind: "Robot",
  site: "",
  ttl: 7200,
  public: false,
  robotID: "",
  robotModel: "",
  nodeClass: "",
  address: "",
  uplink: "",
};

function defaultRobotLabels(form: JoinCodeForm, model: string, classes: NodeClasses): string {
  const robotID = form.robotID.trim() || robotIDOfNode(form.nodeName);
  return Object.entries({
    ...classes[form.nodeClass]?.labels,
    "rlark.io/node-category": "robot",
    ...(model ? { "rlark.io/robot-model": model } : {}),
    ...(robotID ? { "rlark.io/robot-id": robotID } : {}),
  })
    .map(([key, value]) => `${key}=${value}`)
    .join("\n");
}

// The form with what follows from it: the model its class stands for, and the labels and taints as shown and as read.
export function readJoinCodeForm(form: JoinCodeForm, classes: NodeClasses) {
  const robot = form.kind === "Robot";
  const model = nodeClassModel(classes[form.nodeClass]) || form.robotModel;
  const labelText = form.labels ?? (robot ? defaultRobotLabels(form, model, classes) : "");
  const taintText = form.taints ?? (robot ? robotTaint : "");
  return {
    robot,
    model,
    labelText,
    taintText,
    labels: parseLabelLines(labelText),
    taints: parseTaintLines(taintText),
  };
}

export type JoinCodeFacts = ReturnType<typeof readJoinCodeForm>;

export function joinCodeRequest(clusterID: string, form: JoinCodeForm, facts: JoinCodeFacts) {
  const { robot, model, labels, taints } = facts;
  const [site, address, uplink] = [form.site.trim(), form.address.trim(), form.uplink.trim()];
  return {
    cluster_id: clusterID,
    node_name: form.nodeName.trim(),
    ...(site ? { site } : {}),
    ...(address ? { address } : {}),
    ...(uplink ? { uplink } : {}),
    ...(robot
      ? { node_class: form.nodeClass, machine: { category: "Robot" as const, model } }
      : { machine: { category: "Server" as const } }),
    ...(Object.keys(labels.labels).length ? { labels: labels.labels } : {}),
    ...(taints.taints.length ? { taints: taints.taints } : {}),
    ttl_seconds: form.ttl,
    ...(form.public ? { public: true } : {}),
  };
}
