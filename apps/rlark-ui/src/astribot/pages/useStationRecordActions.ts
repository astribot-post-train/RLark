import { useState } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import { nodeAdmissionsApi } from "../joiningApi";
import { stationsApi, type StationItem } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { bilingual } from "../i18n";
import { stationDeletable, stationHasNodeUIDConflict } from "../lib/stationRecord";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import { keyOf } from "../lib/stationKeys";

function confirmRemoval(item: StationItem, uidConflict: boolean, zh: boolean) {
  const t = bilingual(zh);
  const { name } = item.metadata;
  const uid = item.spec.nodeUID.slice(0, 8);
  return uidConflict
    ? confirmInPage(
        t(
          `清除 ${name} 的旧场站登记？\n\n同名新节点会保留。`,
          `Clear the old enrollment for ${name}?\n\nThe replacement Node will be preserved.`,
        ),
        t("清除", "Clear"),
        zh,
      )
    : confirmInPage(
        t(
          `删除场站节点记录 ${name}（节点 UID ${uid}）？\n\n删除后不能恢复；这个名字的节点如果还在上报，会按新机器重新登记。`,
          `Delete the site node record ${name} (Node UID ${uid})?\n\nIt cannot be brought back; a node of the name that still reports registers again as a new machine.`,
        ),
        t("删除", "Delete"),
        zh,
      );
}

const confirmRevoke = (name: string, zh: boolean) => {
  const t = bilingual(zh);
  return confirmInPage(
    t(`作废 ${name} 的入网码？`, `Revoke the join code of ${name}?`),
    t("作废", "Revoke"),
    zh,
  );
};

// Does the work and reads the page again; a refusal is told at the station the action was for.
function useStationAct(load: () => Promise<void>) {
  const [actionError, setActionError] = useState<{ key: string; message: string }>();
  const act = async (key: string, work: () => Promise<unknown>) => {
    setActionError(undefined);
    try {
      await work();
      await load();
    } catch (reason) {
      setActionError({ key, message: (reason as Error).message });
    }
  };
  return { act, actionError, setActionError };
}

type useStationRecordActionsProps = {
  clusters: ClusterSummary[];
  nodesByKey: Record<string, CRDNode>;
  zh: boolean;
  load: () => Promise<void>;
  onJoin: (reissued: IssuedNodeAdmission) => void;
};

// What RLark keeps of a node: its station record and its join code.
export function useStationRecordActions({
  clusters,
  nodesByKey,
  zh,
  load,
  onJoin,
}: useStationRecordActionsProps) {
  const [deletePending, setDeletePending] = useState("");
  const [admissionPending, setAdmissionPending] = useState<{
    key: string;
    kind: "reissue" | "revoke";
  }>();
  const { act, actionError, setActionError } = useStationAct(load);

  const removeRecord = async (item: StationItem) => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    const hasNode = key in nodesByKey;
    const uidConflict = stationHasNodeUIDConflict(item);
    if (deletePending || !itemCluster || !stationDeletable(item, hasNode)) return;
    if (!(await confirmRemoval(item, uidConflict, zh))) return;
    const { name, uid } = item.metadata;
    setDeletePending(key);
    await act(key, () =>
      uidConflict
        ? // stationDeletable holds a conflicting record without a UID back.
          stationsApi.forgetConflictingStation(name, itemCluster.id, uid!)
        : stationsApi.deleteStation(name, itemCluster.id),
    );
    setDeletePending("");
  };

  const actAdmission = async (item: StationItem, kind: "reissue" | "revoke") => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    const { name } = item.metadata;
    if (!itemCluster || admissionPending || deletePending === key) return;
    if (kind === "revoke" && !(await confirmRevoke(name, zh))) return;
    setAdmissionPending({ key, kind });
    await act(key, async () => {
      if (kind === "reissue") onJoin(await nodeAdmissionsApi.reissue(name, itemCluster.id));
      else await nodeAdmissionsApi.revoke(name, itemCluster.id);
    });
    setAdmissionPending(undefined);
  };

  return {
    deletePending,
    admissionPending,
    actionError,
    setActionError,
    removeRecord,
    actAdmission,
  };
}
