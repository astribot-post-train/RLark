import { useCallback, useState } from "react";
import { ChevronDown, RefreshCw } from "lucide-react";
import { useAutoRefresh } from "../../hooks";
import { machinesApi, nodeAdmissionsApi, nodeJoinsApi } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine.js";
import type { NodeJoin } from "../lib/nodeJoin";
import type { IssuedNodeAdmission, NodeAdmission } from "../lib/siteNodeDisplay";
import { JoinOperationRow } from "./JoinOperationRow";
import { joinOperations, operationStatusLabels, splitJoinOperations, type JoinOperation } from "./joinOperations";

// The records the rail is made of, read again every 3 s; one that cannot be read keeps what was read before.
function useJoinRecords(clusterID: string) {
  const [machines, setMachines] = useState<Machine[]>([]);
  const [sshJoins, setSSHJoins] = useState<NodeJoin[]>([]);
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const [error, setError] = useState("");
  const [loaded, setLoaded] = useState(false);

  const refresh = useCallback(async () => {
    const results = await Promise.allSettled([
      machinesApi.list(),
      clusterID ? nodeJoinsApi.list(clusterID) : Promise.resolve([]),
      clusterID ? nodeAdmissionsApi.list(clusterID) : Promise.resolve({ items: [] }),
    ]);
    const [machineResult, sshResult, admissionResult] = results;
    if (machineResult.status === "fulfilled") setMachines(machineResult.value.items);
    if (sshResult.status === "fulfilled") setSSHJoins(sshResult.value);
    if (admissionResult.status === "fulfilled") setAdmissions(admissionResult.value.items);
    const failed = results.find((result) => result.status === "rejected");
    setError(failed ? (failed.reason as Error).message : "");
    setLoaded(true);
  }, [clusterID]);
  useAutoRefresh(refresh, 3000, [clusterID]);
  return { machines, sshJoins, admissions, error, loaded, refresh };
}

function OperationCounts({ active, zh }: { active: JoinOperation[]; zh: boolean }) {
  return (
    <div className="join-rail-summary" aria-live="polite">
      {(["running", "failed", "waiting"] as const).map((status) => {
        const count = active.filter((item) => item.status === status).length;
        return count > 0 ? (
          <span key={status} className={`join-rail-chip is-${status}`}>
            {bilingual(zh)(...operationStatusLabels[status])} {count}
          </span>
        ) : null;
      })}
    </div>
  );
}

function RailHead({ zh, onRefresh }: { zh: boolean; onRefresh: () => void }) {
  const t = bilingual(zh);
  return (
    <header className="join-rail-head">
      <div>
        <h2 id="join-rail-title">{t("入网操作", "Join operations")}</h2>
        <p>{t("操作在服务端继续，离开页面不会中断。", "Operations continue on the server when you leave.")}</p>
      </div>
      <button
        type="button"
        className="icon-button"
        onClick={onRefresh}
        aria-label={t("刷新操作", "Refresh operations")}
      >
        <RefreshCw size={15} />
      </button>
    </header>
  );
}

export function JoinOperationRail({
  zh,
  clusterID,
  onOpenSSH,
  onOpenMachines,
  onReissue,
}: {
  zh: boolean;
  clusterID: string;
  onOpenSSH: (name: string) => void;
  onOpenMachines: () => void;
  onReissue: (issued: IssuedNodeAdmission) => void;
}) {
  const t = bilingual(zh);
  const { error, loaded, refresh, ...records } = useJoinRecords(clusterID);
  const { pending: busy, error: actionError, run: runAction } = useAction();
  const { active, history } = splitJoinOperations(joinOperations(records, clusterID, zh));
  const actions = { clusterID, busy, runAction, refresh, onOpenSSH, onOpenMachines, onReissue };
  // The operations whose stages are shown; one stays open when it finishes and moves to the joined ones.
  const [open, setOpen] = useState<string[]>([]);
  const toggle = (key: string) =>
    setOpen((current) => (current.includes(key) ? current.filter((item) => item !== key) : [...current, key]));
  const renderRow = (item: JoinOperation) => (
    <JoinOperationRow
      key={item.key}
      item={item}
      open={open.includes(item.key)}
      zh={zh}
      actions={actions}
      onToggle={() => toggle(item.key)}
    />
  );
  const emptyText = history.length
    ? t("没有正在进行的入网", "No join in progress")
    : t("暂无入网操作", "No join operations yet");

  return (
    <section className="table-panel join-rail" aria-labelledby="join-rail-title" aria-busy={!loaded}>
      <RailHead zh={zh} onRefresh={() => void refresh()} />
      {active.length > 0 && <OperationCounts active={active} zh={zh} />}
      {error && (
        <div className="cert-error" role="alert">
          {t(`操作记录读取失败：${error}`, `Could not load operations: ${error}`)}
        </div>
      )}
      {actionError && (
        <div className="cert-error" role="alert">
          {t(`操作失败：${actionError}`, `Action failed: ${actionError}`)}
        </div>
      )}
      {active.length > 0 && <div className="join-rail-list">{active.map(renderRow)}</div>}
      {!active.length && loaded && !error && <p className="join-rail-empty">{emptyText}</p>}
      {history.length > 0 && (
        <details className="join-rail-history astribot-disclosure">
          <summary>
            <span>{t(`已加入 ${history.length}`, `${history.length} joined`)}</span>
            <ChevronDown className="astribot-disclosure-chevron" size={14} />
          </summary>
          <div className="join-rail-list">{history.map(renderRow)}</div>
        </details>
      )}
    </section>
  );
}
