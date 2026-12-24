import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { DiscoveryScanControl } from "../components/DiscoveryScan";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine.js";
import {
  canJoinCluster,
  filterMachines,
  type MachineFilter,
  type MachineSource,
} from "../lib/machineSelection";
import { machineClassAccess } from "../lib/nodeClass";
import { ClassCredentialsPanel } from "./ClassCredentialsPanel";
import type { JoinMethod } from "./JoinMethodShared";
import { UnjoinedMachineFilters } from "./UnjoinedMachineFilters";
import { ManualSSHRow, ScannedMachineCard } from "./UnjoinedMachineRows";
import { MachineColumnHeads, MachineSelectionBar, NoJoinableNotice } from "./UnjoinedMachineSelection";
import type { useTickedMachines } from "./useTickedMachines";
import type { useUnjoinedMachines } from "./useUnjoinedMachines";

function placeholderText(
  { list, error, discovery: { scan } }: ReturnType<typeof useUnjoinedMachines>,
  source: MachineSource,
  zh: boolean,
) {
  const t = bilingual(zh);
  if (!list) {
    return error
      ? t("机器列表读取失败…", "Could not load machines…")
      : t("正在读取机器…", "Loading machines…");
  }
  if (source === "manual") {
    return t(
      "没有手动添加的机器。点击右上角“添加普通电脑/GPU”打开 SSH 入网表单。",
      "No manually added machines. Use Add computer/GPU to open the SSH form.",
    );
  }
  if (scan?.phase === "Running") {
    return t("正在等待 Hub 返回发现结果…", "Waiting for Hub scan results…");
  }
  if (!scan?.id) {
    return t(
      "点击右上角「开始扫描」查找此站点的未入网机器。",
      "Select Start scan above to find unjoined machines at this site.",
    );
  }
  return t(
    "没有符合筛选条件的近期结果。可重新扫描、调整筛选或使用 SSH 入网。",
    "No recent scan results match. Scan again, adjust filters, or join over SSH.",
  );
}

function MachinesPanelHead({
  zh,
  visibleCount,
  machines: { scanned, manual, discovery, load },
  scanDisabledReason,
}: {
  zh: boolean;
  visibleCount: number;
  machines: ReturnType<typeof useUnjoinedMachines>;
  scanDisabledReason?: string;
}) {
  const t = bilingual(zh);
  const refreshLabel = t("刷新机器列表", "Refresh machines");
  return (
    <header className="astribot-panel-head join-panel-head">
      <div className="join-panel-title">
        <h3>
          {t("未加入的机器", "Machines that have not joined")}{" "}
          <span className="count-pill">{t(`${visibleCount} 台`, `${visibleCount}`)}</span>
        </h3>
        <p>
          {t("扫描发现 ", "Scanned: ")}
          <strong>{scanned.length}</strong>
          {t(" 台 · 手动入网 ", " · Manual joins: ")}
          <strong>{manual.length}</strong>
          {t(" 台", "")}
        </p>
      </div>
      <div className="join-panel-tools">
        <DiscoveryScanControl {...discovery} zh={zh} disabledReason={scanDisabledReason} />
        <button
          type="button"
          className="icon-button"
          onClick={() => void load()}
          aria-label={refreshLabel}
          title={refreshLabel}
        >
          <RefreshCw size={15} />
        </button>
      </div>
    </header>
  );
}

type Props = {
  zh: boolean;
  clusterID: string;
  site: string;
  scanDisabledReason?: string;
  machines: ReturnType<typeof useUnjoinedMachines>;
  selection: ReturnType<typeof useTickedMachines>;
  onJoin: (targets: Machine[]) => void;
  onViewProgress: () => void;
  onUseMethod: (method: JoinMethod) => void;
  onOpenSSHJoin: (record: string) => void;
};

function MachineGrid({
  zh,
  clusterID,
  site,
  machines: { list, now },
  selection,
  visible,
  onJoin,
  onViewProgress,
  onOpenSSHJoin,
}: Omit<Props, "scanDisabledReason" | "onUseMethod"> & {
  visible: ReturnType<typeof filterMachines>;
}) {
  return (
    <div className="join-machine-grid">
      {visible.scanned.map((machine) => {
        const selectable = canJoinCluster(machine, clusterID);
        return (
          <ScannedMachineCard
            key={machine.name}
            zh={zh}
            machine={machine}
            classes={list?.classes ?? {}}
            clusterID={clusterID}
            now={now}
            selectable={selectable}
            checked={selectable && selection.ticked.includes(machine.name)}
            onToggle={() => selection.toggle(machine.name)}
            onJoin={() => onJoin([machine])}
            onViewProgress={onViewProgress}
          />
        );
      })}
      {visible.manual.map((item) => (
        <ManualSSHRow
          key={item.record}
          zh={zh}
          item={item}
          site={site}
          onOpen={() => onOpenSSHJoin(item.record)}
        />
      ))}
    </div>
  );
}

// The list of the machines not in the cluster, with its scan, class passwords, filters and what is ticked in it.
export function UnjoinedMachinesPanel({ scanDisabledReason, onUseMethod, ...gridProps }: Props) {
  const { zh, clusterID, machines, selection, onJoin } = gridProps;
  const { list, load, scanned, manual } = machines;
  const { chosen, ticked, setTicked } = selection;
  const [filter, setFilter] = useState<MachineFilter>({ source: "all", kind: "all", query: "" });
  const visible = filterMachines(scanned, manual, filter);
  const visibleCount = visible.scanned.length + visible.manual.length;
  const joinable = visible.scanned
    .filter((machine) => canJoinCluster(machine, clusterID))
    .map((machine) => machine.name);

  return (
    <section className="join-panel astribot-panel-card join-machines-panel" aria-busy={!list}>
      <MachinesPanelHead
        zh={zh}
        visibleCount={visibleCount}
        machines={machines}
        scanDisabledReason={scanDisabledReason}
      />
      <ClassCredentialsPanel
        zh={zh}
        scanClasses={machineClassAccess(list?.classes ?? {})}
        onSaved={load}
      />
      <UnjoinedMachineFilters
        zh={zh}
        scanned={scanned}
        manualCount={manual.length}
        filter={filter}
        onFilter={(change) => setFilter((cur) => ({ ...cur, ...change }))}
        onAddOverSSH={() => onUseMethod("ssh")}
      />
      <MachineColumnHeads zh={zh} joinable={joinable} ticked={ticked} setTicked={setTicked} />
      {!list || visibleCount === 0 ? (
        <div className="join-machines-empty muted" role={list ? undefined : "status"}>
          {placeholderText(machines, filter.source, zh)}
        </div>
      ) : (
        <MachineGrid {...gridProps} visible={visible} />
      )}
      {visible.scanned.length > 0 && joinable.length === 0 && (
        <NoJoinableNotice zh={zh} onUseMethod={onUseMethod} />
      )}
      {joinable.length > 0 && (
        <MachineSelectionBar
          zh={zh}
          count={chosen.length}
          joinDisabled={!clusterID}
          onClear={() => setTicked([])}
          onJoin={() => onJoin(chosen)}
        />
      )}
    </section>
  );
}
