import { bilingual } from "../i18n.js";

// What an administrator confirms before a node's scheduling changes. A Task that a drain stopped stays stopped until
// its Job is started again, so both say so.

export function resumeSchedulingQuestion(node: string, zh: boolean) {
  return bilingual(zh)(
    `确认恢复节点“${node}”的调度吗？被排空停止的任务需要显式启动对应的任务（Job）才会恢复。`,
    `Resume scheduling on node "${node}"? Explicitly start the corresponding Job to resume tasks stopped by the drain.`,
  );
}

export function drainQuestion(node: string, zh: boolean) {
  return bilingual(zh)(
    `确认排空节点“${node}”吗？系统会暂停向该节点调度新任务，并停止该节点上受排空影响的 RLark 任务。请显式启动对应的任务（Job）以恢复运行。`,
    `Drain node "${node}"? This pauses new scheduling and stops affected RLark tasks on the node. Explicitly start the corresponding Job to resume them.`,
  );
}
