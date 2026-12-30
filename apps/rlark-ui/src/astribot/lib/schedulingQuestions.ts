import { bilingual } from "../i18n.js";

// What an administrator confirms before a node's scheduling changes. A Task that a drain stopped stays stopped until
// its Job is started again, so resuming and draining say so.

export function pauseSchedulingQuestion(node: string, zh: boolean) {
  return bilingual(zh)(
    `确认对节点“${node}”执行暂停调度吗？执行后将停止把新的 AstriGuard 任务调度到该节点，节点上的其他工作负载不受影响，已运行任务也不会被终止。`,
    `Pause scheduling on node "${node}"? New AstriGuard tasks will stop being scheduled to it. Other workloads on the node are unaffected and running tasks remain active.`,
  );
}

export function resumeSchedulingQuestion(node: string, zh: boolean) {
  return bilingual(zh)(
    `确认恢复节点“${node}”的调度吗？被排空停止的任务需要显式启动对应的任务（Job）才会恢复。`,
    `Resume scheduling on node "${node}"? Explicitly start the corresponding Job to resume tasks stopped by the drain.`,
  );
}

export function drainQuestion(node: string, zh: boolean) {
  return bilingual(zh)(
    `确认排空节点“${node}”吗？系统会暂停向该节点调度新任务，并停止该节点上受排空影响的 AstriGuard 任务。请显式启动对应的任务（Job）以恢复运行。`,
    `Drain node "${node}"? This pauses new scheduling and stops affected AstriGuard tasks on the node. Explicitly start the corresponding Job to resume them.`,
  );
}
