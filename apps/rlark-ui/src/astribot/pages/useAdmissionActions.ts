import { useState } from "react";
import { nodeAdmissionsApi } from "../joiningApi";
import { stationsApi, type NodeOperation } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { bilingual } from "../i18n";
import { pollNodeOperation } from "../lib/nodeOperation";
import { isRejoinTerminal } from "../lib/robotRejoinTask";
import type { IssuedNodeAdmission, NodeAdmission } from "../lib/siteNodeDisplay";

// Why a clearing did not succeed, or has not been seen to; "" for one that did.
function clearingProblem(operation: NodeOperation, zh: boolean): string {
  const t = bilingual(zh);
  const phase = operation.status?.phase;
  if (phase === "Succeeded") return "";
  const condition = operation.status?.conditions?.find((item) => item.type === "Progressing");
  const outcome = isRejoinTerminal(phase)
    ? t("清理停下：", "Clearing stopped: ")
    : t("还没看到清理结束，进展见节点操作记录：", "Clearing not seen to finish yet; follow it in Node operations: ");
  return `${outcome}${condition?.reason ?? ""} ${condition?.message ?? ""}`;
}

// What an administrator does to an admission record, one at a time: pending names the node it runs on.
export function useAdmissionActions({ zh, onReissued, onChanged }: {
  zh: boolean;
  onReissued: (admission: IssuedNodeAdmission) => void;
  onChanged: () => Promise<void>;
}) {
  const t = bilingual(zh);
  const [pending, setPending] = useState("");
  const [error, setError] = useState("");

  const act = async (nodeName: string, work: () => Promise<unknown>) => {
    setPending(nodeName);
    setError("");
    try {
      await work();
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setPending("");
    }
  };

  const reissue = ({ node_name, cluster_id }: NodeAdmission) =>
    act(node_name, async () => onReissued(await nodeAdmissionsApi.reissue(node_name, cluster_id)));

  const revoke = async ({ node_name, cluster_id }: NodeAdmission) => {
    const question = t(`作废 ${node_name} 的入网码？`, `Revoke the join code of ${node_name}?`);
    if (!(await confirmInPage(question, t("作废", "Revoke"), zh))) return;
    await act(node_name, async () => {
      await nodeAdmissionsApi.revoke(node_name, cluster_id);
      await onChanged();
    });
  };

  // A join that has not made a node starts over: the name is cleared (a removal by name, which clears what RLark
  // keeps of a name its cluster has no Node of) and the admission is gone or open for a new code.
  const restart = async ({ node_name, cluster_id }: NodeAdmission) => {
    const question = t(
      `清掉 ${node_name} 这次没走完的入网？\n\n集群里已有这个节点就按删除节点处理；没有就退役它的场站节点记录、删掉这条入网记录，放出公钥和隧道地址。之后重新发码或 SSH 入网。机器上的安装程序如果还在跑，先等它停下或在机器上停掉它。`,
      `Clear the unfinished join of ${node_name}?\n\nA Node of the name in its cluster is removed; otherwise its site node record is retired and this admission deleted, freeing its key and tunnel address. Then give out a new code or join it by SSH. If the installer still runs on the machine, wait for it to stop or stop it there first.`,
    );
    if (!(await confirmInPage(question, t("清掉", "Clear"), zh))) return;
    await act(node_name, async () => {
      const requestID = `restart-${node_name}-${Date.now().toString(36)}`;
      const started = await stationsApi.removeNode(cluster_id, node_name, requestID);
      const followed = await pollNodeOperation(started.metadata.name, cluster_id, {
        intervalMs: 2000,
        maxAttempts: 90,
        onUpdate: () => setError(""),
        onError: (reason) => setError((reason as Error).message),
      });
      const problem = clearingProblem(followed ?? started, zh);
      if (problem) setError(problem);
      await onChanged();
    });
  };

  return { pending, error, reissue, revoke, restart };
}
