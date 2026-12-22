import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { DiscoveryScanControl } from "../components/DiscoveryScan";
import { bilingual } from "../i18n";
import {
  machineClassAccess,
  machineLabelChoices,
  type Machine,
  type MachineList,
} from "../lib/machine.js";
import {
  canJoinCluster,
  filterMachines,
  labelOverrides,
  stillJoinable,
  type MachineFilter,
  type MachineSource,
} from "../lib/machineSelection";
import { ClassCredentialsPanel } from "./ClassCredentialsPanel";
import { JoinMachinesDialog } from "./JoinMachinesDialog";
import type { JoinMethod } from "./JoinMethodShared";
import { UnjoinedMachineFilters } from "./UnjoinedMachineFilters";
import { ManualSSHRow, ScannedMachineCard } from "./UnjoinedMachineRows";
import {
  ClassDifferencesForm,
  MachineColumnHeads,
  MachineSelectionBar,
  NoJoinableNotice,
} from "./UnjoinedMachineSelection";
import { useUnjoinedMachines } from "./useUnjoinedMachines";

function emptyMachinesHint(
  source: MachineSource,
  scan: { id: string; phase: string } | null | undefined,
  zh: boolean,
) {
  const t = bilingual(zh);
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
    <header className="join-panel-head">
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

function MachineGrid({
  zh,
  clusterID,
  site,
  now,
  classes,
  machines,
  ticked,
  onToggle,
  onJoin,
  onViewProgress,
  onOpenSSHJoin,
}: {
  zh: boolean;
  clusterID: string;
  site: string;
  now: number;
  classes: MachineList["classes"];
  machines: ReturnType<typeof filterMachines>;
  ticked: string[];
  onToggle: (name: string) => void;
  onJoin: (machine: Machine) => void;
  onViewProgress: () => void;
  onOpenSSHJoin: (record: string) => void;
}) {
  return (
    <div className="join-machine-grid">
      {machines.scanned.map((machine) => {
        const selectable = canJoinCluster(machine, clusterID);
        return (
          <ScannedMachineCard
            key={machine.name}
            zh={zh}
            machine={machine}
            classes={classes}
            clusterID={clusterID}
            now={now}
            selectable={selectable}
            checked={selectable && ticked.includes(machine.name)}
            onToggle={() => onToggle(machine.name)}
            onJoin={() => onJoin(machine)}
            onViewProgress={onViewProgress}
          />
        );
      })}
      {machines.manual.map((item) => (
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

type SetTicked = (update: string[] | ((current: string[]) => string[])) => void;

// The machines being confirmed, as they were when chosen, and the labels typed for them; none while it is closed.
function useJoinDialog({
  clusterID,
  machines: { list, discovery, load },
  setTicked,
}: {
  clusterID: string;
  machines: ReturnType<typeof useUnjoinedMachines>;
  setTicked: SetTicked;
}) {
  const [machines, setMachines] = useState<Machine[]>([]);
  const [labels, setLabels] = useState<Record<string, string>>({});

  const canSubmitMachines = () => {
    const submittedAt = Date.now();
    return machines.every((machine) => {
      const current = list?.items.find(({ name }) => name === machine.name);
      return stillJoinable(machine, current, clusterID, discovery.scan?.id, submittedAt);
    });
  };
  const onJoined = async (joined: string[]) => {
    setTicked((cur) => cur.filter((name) => !joined.includes(name)));
    await load();
    // A refused machine stays in the dialog, to be corrected and submitted again.
    setMachines((cur) => cur.filter((machine) => !joined.includes(machine.name)));
  };

  return {
    machines,
    labels,
    canSubmitMachines,
    onJoined,
    open: (targets: Machine[], targetLabels: Record<string, string>) => {
      setMachines(targets);
      setLabels(targetLabels);
    },
    close: () => setMachines([]),
  };
}

export function UnjoinedMachines({
  zh,
  clusterID,
  clusterName,
  site,
  scanDisabledReason,
  ticked,
  setTicked,
  onViewProgress,
  onUseMethod,
  onOpenSSHJoin,
}: {
  zh: boolean;
  clusterID: string;
  clusterName: string;
  site: string;
  scanDisabledReason?: string;
  ticked: string[];
  setTicked: SetTicked;
  onViewProgress: () => void;
  onUseMethod: (method: JoinMethod) => void;
  onOpenSSHJoin: (record: string) => void;
}) {
  const t = bilingual(zh);
  const machines = useUnjoinedMachines({ clusterID, site, zh });
  const { list, now, error, load, discovery, scanned, manual } = machines;
  const [labels, setLabels] = useState<Record<string, string>>({});
  const [filter, setFilter] = useState<MachineFilter>({ source: "all", kind: "all", query: "" });
  const joinDialog = useJoinDialog({ clusterID, machines, setTicked });

  const classes = list?.classes ?? {};
  const visible = filterMachines(scanned, manual, filter);
  const visibleCount = visible.scanned.length + visible.manual.length;
  const joinable = visible.scanned
    .filter((machine) => canJoinCluster(machine, clusterID))
    .map((machine) => machine.name);
  const chosen = scanned.filter(
    (machine) => canJoinCluster(machine, clusterID) && ticked.includes(machine.name),
  );
  const labelChoices = machineLabelChoices(chosen, classes);

  const loadingHint = error
    ? t("机器列表读取失败…", "Could not load machines…")
    : t("正在读取机器…", "Loading machines…");

  const toggle = (name: string) =>
    setTicked((cur) =>
      cur.includes(name) ? cur.filter((item) => item !== name) : [...cur, name],
    );
  // The label form is about the ticked machines: a row's own Join of another machine takes none of it.
  const openJoinDialog = (targets: Machine[]) => {
    const areTicked = targets.every((machine) => ticked.includes(machine.name));
    joinDialog.open(targets, areTicked ? labelOverrides(labels, labelChoices) : {});
  };

  return (
    <>
      <section className="join-panel astribot-panel-card join-machines-panel" aria-busy={!list}>
        <MachinesPanelHead
          zh={zh}
          visibleCount={visibleCount}
          machines={machines}
          scanDisabledReason={scanDisabledReason}
        />
        <ClassCredentialsPanel zh={zh} scanClasses={machineClassAccess(classes)} onSaved={load} />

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
            {list ? emptyMachinesHint(filter.source, discovery.scan, zh) : loadingHint}
          </div>
        ) : (
          <MachineGrid
            zh={zh}
            clusterID={clusterID}
            site={site}
            now={now}
            classes={classes}
            machines={visible}
            ticked={ticked}
            onToggle={toggle}
            onJoin={(machine) => openJoinDialog([machine])}
            onViewProgress={onViewProgress}
            onOpenSSHJoin={onOpenSSHJoin}
          />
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
            onJoin={() => openJoinDialog(chosen)}
          />
        )}
      </section>

      {Object.keys(labelChoices).length > 0 && (
        <ClassDifferencesForm
          zh={zh}
          choices={labelChoices}
          labels={labels}
          onChange={(key, value) => setLabels((cur) => ({ ...cur, [key]: value }))}
        />
      )}
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      {joinDialog.machines.length > 0 && (
        <JoinMachinesDialog
          zh={zh}
          clusterID={clusterID}
          clusterName={clusterName}
          machines={joinDialog.machines}
          classes={classes}
          labels={joinDialog.labels}
          canSubmitMachines={joinDialog.canSubmitMachines}
          onClose={joinDialog.close}
          onJoined={joinDialog.onJoined}
          onUseCode={() => {
            joinDialog.close();
            onUseMethod("code");
          }}
        />
      )}
    </>
  );
}
