import { useState } from "react";
import { putClusterField } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { ClusterSummary } from "../lib/clusterDisplay";
import { displayNameError, displayNameFailure, displayNameMessage } from "../lib/displayName";

function ClusterTextField({
  label,
  hint,
  value,
  placeholder,
  autoFocus,
  pending,
  onChange,
  onEnter,
}: {
  label: string;
  hint: string;
  value: string;
  placeholder: string;
  autoFocus?: boolean;
  pending: boolean;
  onChange: (value: string) => void;
  onEnter: () => void;
}) {
  return (
    <div className="form-section">
      <div className="form-section-head">
        <small>{label}</small>
      </div>
      <input
        value={value}
        maxLength={64}
        autoFocus={autoFocus}
        disabled={pending}
        placeholder={placeholder}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter") onEnter();
        }}
      />
      <small className="muted" style={{ display: "block", marginTop: 4 }}>
        {hint}
      </small>
    </div>
  );
}

function RenameHead({ pending, zh, onClose }: { pending: boolean; zh: boolean; onClose: () => void }) {
  const t = bilingual(zh);
  return (
    <div className="modal-head">
      <div>
        <span className="eyebrow">{t("集群显示名与物理位置", "Cluster display name and place")}</span>
        <h2 id="cluster-rename-title">{t("名称与位置", "Name and place")}</h2>
      </div>
      <button className="icon-button" disabled={pending} onClick={onClose} aria-label={t("关闭", "Close")}>
        ×
      </button>
    </div>
  );
}

type ClusterRenameDialogProps = {
  cluster: ClusterSummary;
  clusters: ClusterSummary[];
  zh: boolean;
  onClose: () => void;
  onSaved: () => Promise<unknown>;
};

function useClusterRename({ cluster, clusters, zh, onClose, onSaved }: ClusterRenameDialogProps) {
  const savedName = cluster.displayName ?? "";
  const savedLocation = cluster.location ?? "";
  const [displayName, setDisplayName] = useState(savedName);
  const [location, setLocation] = useState(savedLocation);
  const { pending, error, setError, run } = useAction();

  const store = async () => {
    const [nextName, nextLocation] = [displayName.trim(), location.trim()];
    if (nextName !== savedName) {
      await putClusterField(cluster.id, "display-name", { displayName: nextName });
    }
    if (nextLocation !== savedLocation) {
      await putClusterField(cluster.id, "location", { location: nextLocation });
    }
    await onSaved();
    onClose();
  };
  const save = () => {
    const existing = clusters.map(({ id, displayName: shown }) => ({ id, name: id, displayName: shown }));
    const invalid = displayNameError(displayName, cluster.id, existing);
    if (invalid) return setError(displayNameMessage(invalid, "cluster", zh));
    void run(() =>
      store().catch((reason: unknown) => {
        throw new Error(displayNameFailure(reason, "cluster", zh));
      }),
    );
  };
  return { displayName, setDisplayName, location, setLocation, pending, error, save };
}

function RenameFields({
  clusterID,
  rename,
  zh,
}: {
  clusterID: string;
  rename: ReturnType<typeof useClusterRename>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <>
      <div className="form-section">
        <div className="form-section-head">
          <small>{t("集群 ID（不变）", "Cluster ID (never changes)")}</small>
        </div>
        <code className="real-name">{clusterID}</code>
      </div>
      <ClusterTextField
        label={t("显示名", "Display name")}
        hint={t(
          "留空则显示 ID。最多 64 个字符，支持中英文、数字以及-_.",
          "Leave empty to show the ID. At most 64 Chinese/English letters, digits, -, _ and .",
        )}
        value={rename.displayName}
        placeholder={clusterID}
        autoFocus
        pending={rename.pending}
        onChange={rename.setDisplayName}
        onEnter={rename.save}
      />
      <ClusterTextField
        label={t("物理位置", "Location")}
        hint={t(
          "集群里的节点都显示这个位置，单个节点设置了自己的位置时以节点为准。",
          "Every node of the cluster shows it, unless a node names its own.",
        )}
        value={rename.location}
        placeholder={t("例如 东莞", "e.g. Dongguan")}
        pending={rename.pending}
        onChange={rename.setLocation}
        onEnter={rename.save}
      />
    </>
  );
}

export function ClusterRenameDialog(props: ClusterRenameDialogProps) {
  const { cluster, zh, onClose } = props;
  const t = bilingual(zh);
  const rename = useClusterRename(props);
  const { pending, error } = rename;
  return (
    <div className="modal-backdrop cluster-rename-backdrop">
      <div
        className="modal"
        style={{ maxWidth: 480 }}
        role="dialog"
        aria-modal="true"
        aria-labelledby="cluster-rename-title"
      >
        <RenameHead pending={pending} zh={zh} onClose={onClose} />
        <div className="modal-body">
          <RenameFields clusterID={cluster.id} rename={rename} zh={zh} />
          {error && (
            <div className="cert-error" role="alert" style={{ marginBottom: 12 }}>
              {error}
            </div>
          )}
          <div className="step-actions">
            <button className="secondary-button" disabled={pending} onClick={onClose}>
              {t("取消", "Cancel")}
            </button>
            <button className="primary-button" disabled={pending} onClick={rename.save}>
              {pending ? t("保存中…", "Saving…") : t("保存", "Save")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
