import {
  defaultClusterName,
  provisionStages,
  tunnelEndpointProblem,
  type ClusterProvision,
  type Lang,
  type NewClusterForm,
} from "./clusterProvision.js";

export type NewClusterField = keyof NewClusterForm;

const label = /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/;

// What is wrong with each field of the form; empty when it can be sent.
export function newClusterFieldProblems(form: NewClusterForm, lang: Lang): Partial<Record<NewClusterField, string>> {
  const problems: Partial<Record<NewClusterField, string>> = {};
  const zh = lang === "zh";
  if (!form.clusterType) problems.clusterType = zh ? "选择集群类型：GPU 集群或机器人集群" : "Choose the cluster type: GPU or robot";
  const site = form.site.trim();
  if (!label.test(site)) problems.site = zh ? "场地名只能用小写字母、数字和 -" : "The site is lower-case letters, digits and -";
  // The name given, or the default one once the site is valid (a long site makes it too long).
  const cluster = form.cluster.trim() || (form.clusterType && !problems.site ? defaultClusterName(site, form.clusterType) : "");
  if (cluster && (!cluster.startsWith("rlark-") || !label.test(cluster)))
    problems.cluster = zh
      ? "集群名以 rlark- 开头，只用小写字母、数字和 -"
      : "The cluster starts with rlark- and is lower-case letters, digits and -";
  if (form.joinBy === "code") {
    if (!label.test(form.nodeName.trim()))
      problems.nodeName = zh ? "节点名只能用小写字母、数字和 -" : "The node name is lower-case letters, digits and -";
    return problems;
  }
  const address = form.address.trim();
  if (!address || (/[\s/@:]/.test(address) && !/^[0-9a-fA-F:]+$/.test(address)))
    problems.address = zh ? "填机器的 IP 或主机名" : "Give the machine's IP address or host name";
  const port = Number(form.port);
  if (!Number.isInteger(port) || port < 1 || port > 65535)
    problems.port = zh ? "SSH 端口是 1-65535" : "The SSH port is 1-65535";
  const credentials = zh ? "填 SSH 账号和密码" : "Give the SSH account and password";
  if (!form.user.trim()) problems.user = credentials;
  if (!form.password) problems.password = credentials;
  const endpointProblem = tunnelEndpointProblem(form.tunnelEndpoint, lang);
  if (endpointProblem) problems.tunnelEndpoint = endpointProblem;
  return problems;
}

// The one problem the submit guard names, or "" when the form can be sent.
export function newClusterProblem(form: NewClusterForm, lang: Lang): string {
  const problems = newClusterFieldProblems(form, lang);
  const order: NewClusterField[] = ["clusterType", "site", "cluster", "nodeName", "address", "port", "user", "password", "tunnelEndpoint"];
  return order.map((field) => problems[field]).find(Boolean) ?? "";
}

export function firstNewClusterProblem(
  problems: Partial<Record<NewClusterField, string>>,
): NewClusterField | undefined {
  return (
    [
      "clusterType",
      "site",
      "cluster",
      "tunnelEndpoint",
      "nodeName",
      "address",
      "port",
      "user",
      "password",
    ] as NewClusterField[]
  ).find((key) => problems[key]);
}

export function newClusterSummary(form: NewClusterForm, lang: Lang) {
  const problems = newClusterFieldProblems(form, lang);
  // A machine that joins by a code is given a name only: what was typed for SSH before is not sent.
  const address = form.joinBy === "code" ? "" : form.address.trim();
  return {
    clusterType:
      form.clusterType || (lang === "zh" ? "未选择" : "Not selected"),
    site: form.site.trim() || "—",
    cluster:
      form.cluster.trim() ||
      (form.clusterType
        ? defaultClusterName(form.site.trim() || "<site>", form.clusterType)
        : "—"),
    machine: (form.joinBy === "code" ? form.nodeName.trim() : address) || "—",
    port: address && form.port,
    tunnelEndpoint:
      (form.joinBy !== "code" && form.tunnelEndpoint.trim()) || (address ? `${address}:51820` : "—"),
    remaining: Object.keys(problems).length,
  };
}

export function provisionProgress(provision: ClusterProvision | undefined) {
  if (!provision)
    return {
      completed: 0,
      total: provisionStages.length,
      percent: 0,
      stageNumber: 0,
      failedStage: "",
    };
  const stages = provision.status?.stages ?? [];
  const completed = stages.filter(
    (stage) => stage.state === "Done" || stage.state === "Skipped",
  ).length;
  const currentIndex = provisionStages.findIndex(
    (stage) => stage.name === provision.status?.stage,
  );
  const stageNumber =
    currentIndex >= 0
      ? currentIndex + 1
      : Math.min(provisionStages.length, completed + 1);
  const failedStage =
    provision.status?.phase === "Failed"
      ? (stages.find((stage) => stage.name === provision.status?.stage)
          ?.message ?? "")
      : "";
  return {
    completed,
    total: provisionStages.length,
    percent: Math.round((completed / provisionStages.length) * 100),
    stageNumber,
    failedStage,
  };
}
