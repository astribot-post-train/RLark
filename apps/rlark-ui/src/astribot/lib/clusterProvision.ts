import type { IClusterProvision } from "../../generated/rlark/rlinf.io/v1alpha1/ClusterProvision.js";
import type { Lang } from "../../i18n.js";
import type { ClusterType } from "../clustersApi.js";
import { bilingual } from "../i18n.js";
import { ipv4Octets, isPort } from "./networkInput.js";
import { stageState, stagesView, stageUpTo, type Stage } from "./stages.js";

// As the Gateway answers it: a stored object, so it has a name and a creation time.
export type ClusterProvision = IClusterProvision & { metadata: { name: string; creationTimestamp: string } };

export interface NewClusterForm {
  // GPU or robot cluster; "" until chosen.
  clusterType: ClusterType | "";
  site: string;
  cluster: string;
  // How the first machine is reached: RLark logs in to it, or it joins by a code (nodeName), which a machine with no
  // address of its own does.
  joinBy: "ssh" | "code";
  nodeName: string;
  address: string;
  port: string;
  user: string;
  password: string;
  // The ip:port other sites dial for the machine's tunnel; empty, its IP at UDP 51820.
  tunnelEndpoint: string;
}

// The stages the Gateway makes a cluster in, in order (astribot/provisioning/workflow/cluster_provision.go).
export const provisionStages: Stage[] = [
  { name: "precheck", zh: "预检", en: "Pre-check" },
  { name: "bundle", zh: "安装包和隧道密钥", en: "Installer and tunnel key" },
  { name: "declare", zh: "声明场地", en: "Declare the site" },
  { name: "control-plane", zh: "控制面", en: "Control plane" },
  { name: "agent", zh: "集群 agent", en: "Cluster agent" },
  { name: "station", zh: "Station 成员", en: "Station member" },
  { name: "addons", zh: "插件和存储", en: "Add-ons and storage" },
  { name: "accept", zh: "验收 Job", en: "Check Job" },
];

function isIPv4Endpoint(value: string): boolean {
  const match = /^([\d.]+):(\d{1,5})$/.exec(value);
  return match !== null && ipv4Octets(match[1]) !== undefined && isPort(Number(match[2]));
}

// A tunnel endpoint is empty (the machine's IP at UDP 51820) or an IPv4 ip:port: for machines behind one public
// address, that address and the UDP port the cloud forwards to the machine.
export function tunnelEndpointProblem(endpoint: string, lang: Lang): string {
  const value = endpoint.trim();
  if (value === "" || isIPv4Endpoint(value)) return "";
  return bilingual(lang === "zh")(
    "隧道公网端点写成 公网IP:UDP端口，例如 180.76.174.250:8100",
    "The tunnel endpoint is public-ip:udp-port, e.g. 180.76.174.250:8100",
  );
}

export function defaultClusterName(
  site: string,
  clusterType: ClusterType,
): string {
  return `rlark-${site.trim()}-${clusterType}`;
}

// A retry from this stage logs in to the machine again: every stage up to Station's.
export function stageNeedsPassword(stage: string): boolean {
  return stageUpTo(provisionStages, stage, "station");
}

export function provisionView(p: ClusterProvision, lang: Lang) {
  const view = stagesView(provisionStages, p.status, lang);
  return {
    ...view,
    retryNeedsPassword: view.canRetry && !!p.spec?.machine && stageNeedsPassword(p.status?.stage ?? ""),
    // It waits for a machine that joins by a code: one can be given out.
    givesCode: !!p.spec?.nodeName && view.phase !== "Succeeded" && p.status?.stage === "control-plane",
    // It reached the machine (the installer was sent): clearing puts the machine back too, with its password.
    clearReachesMachine: !!p.spec?.machine && stageState(view.stages, "bundle") !== "Pending",
  };
}
