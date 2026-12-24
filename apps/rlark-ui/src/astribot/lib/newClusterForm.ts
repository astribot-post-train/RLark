import type { Lang } from "../../i18n.js";
import { clusterTypes } from "../clustersApi.js";
import { bilingual } from "../i18n.js";
import {
  defaultClusterName,
  provisionStages,
  tunnelEndpointProblem,
  type ClusterProvision,
  type NewClusterForm,
} from "./clusterProvision.js";
import { dnsLabel } from "./dnsLabel.js";
import { isPort } from "./networkInput.js";

export type NewClusterField = keyof NewClusterForm;
export type NewClusterProblems = Partial<Record<NewClusterField, string>>;
type Bilingual = ReturnType<typeof bilingual>;

// The cluster's name: the one given, or the default of its site and type; "" before both are there.
function clusterNameOf(form: NewClusterForm, site: string): string {
  return form.cluster.trim() || (form.clusterType && site ? defaultClusterName(site, form.clusterType) : "");
}

// What is wrong with each field of the form; empty when it can be sent.
export function newClusterFieldProblems(form: NewClusterForm, lang: Lang): NewClusterProblems {
  const problems: NewClusterProblems = {};
  const t = bilingual(lang === "zh");
  if (!form.clusterType) problems.clusterType = t("选择集群类型：GPU 集群或机器人集群", "Choose the cluster type: GPU or robot");
  const site = form.site.trim();
  if (!dnsLabel.test(site)) problems.site = t("场地名只能用小写字母、数字和 -", "The site is lower-case letters, digits and -");
  // A default name is judged once its site is valid (a long site makes it too long).
  const cluster = clusterNameOf(form, problems.site ? "" : site);
  if (cluster && (!cluster.startsWith("rlark-") || !dnsLabel.test(cluster)))
    problems.cluster = t(
      "集群名以 rlark- 开头，只用小写字母、数字和 -",
      "The cluster starts with rlark- and is lower-case letters, digits and -",
    );
  return { ...problems, ...(form.joinBy === "code" ? codeJoinProblems(form, t) : sshJoinProblems(form, lang, t)) };
}

function codeJoinProblems(form: NewClusterForm, t: Bilingual): NewClusterProblems {
  return dnsLabel.test(form.nodeName.trim())
    ? {}
    : { nodeName: t("节点名只能用小写字母、数字和 -", "The node name is lower-case letters, digits and -") };
}

function sshJoinProblems(form: NewClusterForm, lang: Lang, t: Bilingual): NewClusterProblems {
  const problems: NewClusterProblems = {};
  const address = form.address.trim();
  const isIPv6 = /^[0-9a-fA-F:]+$/.test(address);
  if (!address || (/[\s/@:]/.test(address) && !isIPv6))
    problems.address = t("填机器的 IP 或主机名", "Give the machine's IP address or host name");
  if (!isPort(Number(form.port))) problems.port = t("SSH 端口是 1-65535", "The SSH port is 1-65535");
  const credentials = t("填 SSH 账号和密码", "Give the SSH account and password");
  if (!form.user.trim()) problems.user = credentials;
  if (!form.password) problems.password = credentials;
  const endpointProblem = tunnelEndpointProblem(form.tunnelEndpoint, lang);
  if (endpointProblem) problems.tunnelEndpoint = endpointProblem;
  return problems;
}

// The fields in the order the page shows them.
const pageOrder: NewClusterField[] = [
  "clusterType", "site", "cluster", "tunnelEndpoint", "nodeName", "address", "port", "user", "password",
];

export function firstNewClusterProblem(problems: NewClusterProblems): NewClusterField | undefined {
  return pageOrder.find((field) => problems[field]);
}

// How the first machine is reached. One that joins by a code is given a name only: what was typed for SSH before is
// not sent.
function firstMachineSummary(form: NewClusterForm) {
  if (form.joinBy === "code") return { machine: form.nodeName.trim() || "—", port: "", tunnelEndpoint: "—" };
  const address = form.address.trim();
  return {
    machine: address || "—",
    port: address && form.port,
    tunnelEndpoint: form.tunnelEndpoint.trim() || (address ? `${address}:51820` : "—"),
  };
}

export function newClusterSummary(form: NewClusterForm, lang: Lang) {
  const site = form.site.trim();
  return {
    clusterType:
      clusterTypes.find((type) => type.value === form.clusterType)?.[lang] ??
      bilingual(lang === "zh")("未选择", "Not selected"),
    site: site || "—",
    cluster: clusterNameOf(form, site || "<site>") || "—",
    ...firstMachineSummary(form),
    remaining: Object.keys(newClusterFieldProblems(form, lang)).length,
  };
}

export function provisionProgress(provision: ClusterProvision | undefined) {
  const total = provisionStages.length;
  if (!provision) return { completed: 0, total, percent: 0, stageNumber: 0, failedStage: "" };
  const { stages = [], stage: current, phase } = provision.status ?? {};
  const completed = stages.filter(({ state }) => state === "Done" || state === "Skipped").length;
  const currentIndex = provisionStages.findIndex(({ name }) => name === current);
  const failure = phase === "Failed" ? stages.find(({ name }) => name === current)?.message : undefined;
  return {
    completed,
    total,
    percent: Math.round((completed / total) * 100),
    stageNumber: currentIndex >= 0 ? currentIndex + 1 : Math.min(total, completed + 1),
    failedStage: failure ?? "",
  };
}
