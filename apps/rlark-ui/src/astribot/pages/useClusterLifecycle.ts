import { useState } from "react";
import { clustersApi } from "../../backend";
import { useAction } from "../components/useAction";
import type { ClusterAction } from "../lib/clusterActions";
import type { ClusterSummary } from "../lib/clusterDisplay";

// A cluster's cordon, drain, delist and delete: chosen in its row's menu, confirmed in a dialog, then sent.
export function useClusterLifecycle({
  reload,
  onDeleted,
}: {
  reload: () => Promise<void>;
  onDeleted: (id: string) => void;
}) {
  const [openMenuID, setOpenMenuID] = useState<string>();
  const [asked, setAsked] = useState<{ cluster: ClusterSummary; action: ClusterAction }>();
  const { pending, error, setError, run } = useAction();

  const ask = (cluster: ClusterSummary, action: ClusterAction) => {
    setError("");
    setOpenMenuID(undefined);
    setAsked({ cluster, action });
  };

  const confirm = (cluster: ClusterSummary, action: ClusterAction) =>
    run(async () => {
      if (action === "delete") {
        await clustersApi.remove(cluster.id);
        onDeleted(cluster.id);
      } else {
        await clustersApi.lifecycle(cluster.id, action);
      }
      await reload();
      setAsked(undefined);
    });

  return { openMenuID, setOpenMenuID, asked, ask, cancel: () => setAsked(undefined), confirm, pending, error };
}
