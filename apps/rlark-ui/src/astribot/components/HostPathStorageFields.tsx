import type { storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";

type HostPathFormFields = Pick<StorageClassFormState, "path" | "fs_type">;

/** Connection fields of a directory the selected nodes have mounted. */
export function HostPathStorageFields({
  s,
  value,
  onChange,
}: {
  s: ReturnType<typeof storageCopy>;
  value: HostPathFormFields;
  onChange: (patch: Partial<HostPathFormFields>) => void;
}) {
  return (
    <div className="form-section">
      <strong>{s.connection}</strong>
      <div className="form-grid">
        <label>
          {s.hostPath} *
          <input
            required
            value={value.path}
            onChange={(e) => onChange({ path: e.target.value })}
            placeholder="/mnt/xc_kpfs/regular/post_train"
          />
          <span className="muted">{s.hostPathHint}</span>
        </label>
        <label className="field">
          {s.fsType}
          <input
            value={value.fs_type}
            onChange={(e) => onChange({ fs_type: e.target.value })}
            placeholder="kingstorage"
          />
          <span className="muted">{s.fsTypeHint}</span>
        </label>
      </div>
    </div>
  );
}
