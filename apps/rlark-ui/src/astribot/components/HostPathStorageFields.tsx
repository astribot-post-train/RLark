import type { storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";
import { StorageTextField } from "./StorageTextField";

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
        <StorageTextField
          label={`${s.hostPath} *`}
          hint={s.hostPathHint}
          required
          value={value.path}
          onChange={(path) => onChange({ path })}
          placeholder="/mnt/xc_kpfs/regular/post_train"
        />
        <StorageTextField
          label={s.fsType}
          hint={s.fsTypeHint}
          value={value.fs_type}
          onChange={(fs_type) => onChange({ fs_type })}
          placeholder="kingstorage"
        />
      </div>
    </div>
  );
}
