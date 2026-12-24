import { Server } from "lucide-react";
import { nodeJoinsApi } from "../api";
import { RetryClear } from "../components/RetryClear";
import { StageList } from "../components/StageList";
import type { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { joinStageLabel, nodeJoinView, type NodeJoin } from "../lib/nodeJoin";

function joinPhaseText(join: NodeJoin, zh: boolean): string {
  const t = bilingual(zh);
  const phase = join.status?.phase;
  if (phase === "Succeeded") return t("已入网", "Joined");
  const stage = joinStageLabel(join.status?.stage ?? "", zh ? "zh" : "en");
  if (phase === "Failed") return t(`停在 ${stage}`, `Stopped at ${stage}`);
  return t(`进行中：${stage}`, `Running: ${stage}`);
}

function clearTexts(succeeded: boolean, zh: boolean) {
  const t = bilingual(zh);
  if (succeeded) {
    return {
      clearNote: t(
        "清掉这条记录。节点还在集群里；要删节点，到场站节点页删。",
        "Clear this record. The node stays in its cluster; remove it on the Site Nodes page.",
      ),
      clearLabel: t("清掉这条记录", "Clear this record"),
    };
  }
  return {
    clearNote: t(
      "不从这一步重试（机器或名字填错）：清掉这次入网。还没执行入网码的，撤掉这次的 Hub 声明和机器上的隧道；已执行的，按名字删除节点。之后可以重新入网。",
      "Not retrying (a wrong machine or name): clear this join. Before its code's line ran, its hub declaration and the tunnel on the machine go; after, the node is removed by name. Then it can join again.",
    ),
    clearLabel: t("清掉这次入网", "Clear this join"),
  };
}

type Run = ReturnType<typeof useAction>["run"];

function SSHJoinProgress({
  join,
  pending,
  zh,
  run,
  onCleared,
  onRefresh,
}: {
  join: NodeJoin;
  pending: boolean;
  zh: boolean;
  run: Run;
  onCleared: (steps: string[]) => void;
  onRefresh: () => Promise<void>;
}) {
  const t = bilingual(zh);
  const name = join.metadata!.name!;
  const view = nodeJoinView(join, zh ? "zh" : "en");
  const hostKey = join.status?.hostKey ?? "";
  const requestedBy = join.spec.requestedBy ?? "";
  return (
    <div className="provision-progress">
      <small className="muted">
        {t(`主机指纹 ${hostKey} · 由 ${requestedBy} 发起`, `Host key ${hostKey} · by ${requestedBy}`)}
      </small>
      <StageList stages={view.stages} zh={zh} />
      <RetryClear
        zh={zh}
        view={view}
        clearReach={t("要登录机器撤掉隧道", "to take the tunnel away")}
        user={join.spec.machine.user}
        pending={pending}
        run={run}
        showSudo={join.metadata?.annotations?.["station.rlark.io/machine-type"] === "Server"}
        retry={async (user, password, sudoPassword) => {
          await nodeJoinsApi.retry(name, password, user, sudoPassword);
          await onRefresh();
        }}
        clear={async (user, password, machineGone, sudoPassword) => {
          onCleared(await nodeJoinsApi.clear(name, password, user, machineGone, sudoPassword));
          await onRefresh();
        }}
        {...clearTexts(view.phase === "Succeeded", zh)}
      />
    </div>
  );
}

// The cluster's SSH joins; the selected one is open under its row.
export function SSHJoinRecords({
  joins,
  selected,
  pending,
  zh,
  run,
  onSelect,
  onCleared,
  onRefresh,
}: {
  joins: NodeJoin[];
  selected: string;
  pending: boolean;
  zh: boolean;
  run: Run;
  onSelect: (record: string) => void;
  onCleared: (steps: string[]) => void;
  onRefresh: () => Promise<void>;
}) {
  const t = bilingual(zh);
  if (joins.length === 0) return null;
  return (
    <section className="join-method-records">
      <header className="join-method-records-head">
        <h4>{t("最近 SSH 入网", "Recent SSH joins")}</h4>
        <span>{t(`${joins.length} 条记录`, `${joins.length} records`)}</span>
      </header>
      <div className="join-ssh-records">
        <div className="cert-list">
          {joins.map((join) => {
            const name = join.metadata!.name!;
            const open = name === selected;
            return (
              <div key={name} className="cert-list-item">
                <div
                  className={"cert-list-row" + (open ? " expanded" : "")}
                  onClick={() => onSelect(open ? "" : name)}
                >
                  <span className="cert-list-icon">
                    <Server size={15} />
                  </span>
                  <span className="cert-list-name">
                    {join.spec.nodeName} · {join.spec.machine.address}
                  </span>
                  <small
                    className={
                      "cert-list-date" + (join.status?.phase === "Failed" ? " cert-error" : "")
                    }
                  >
                    {joinPhaseText(join, zh)}
                  </small>
                </div>
                {open && (
                  <SSHJoinProgress
                    join={join}
                    pending={pending}
                    zh={zh}
                    run={run}
                    onCleared={onCleared}
                    onRefresh={onRefresh}
                  />
                )}
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}
