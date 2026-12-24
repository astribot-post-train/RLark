import type { storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";
import { TextField } from "./TextField";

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
        <TextField
          label={`${s.hostPath} *`}
          required
          value={value.path}
          onChange={(e) => onChange({ path: e.target.value })}
          placeholder="/mnt/xc_kpfs/regular/post_train"
        >
          <span className="muted">{s.hostPathHint}</span>
        </TextField>
        <TextField
          label={s.fsType}
          value={value.fs_type}
          onChange={(e) => onChange({ fs_type: e.target.value })}
          placeholder="kingstorage"
        >
          <span className="muted">{s.fsTypeHint}</span>
        </TextField>
      </div>
    </div>
  );
}
