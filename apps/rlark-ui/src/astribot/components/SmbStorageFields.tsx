import type { Copy } from "../../i18n";
import { bilingual, storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";
import { TextField } from "./TextField";

type SmbStorageFormFields = Pick<
  StorageClassFormState,
  "host" | "share" | "sub_path" | "domain" | "username" | "password"
>;

/** Connection fields of an SMB/NAS storage class. */
export function SmbStorageFields({ copy: c, zh, isEdit, value: form, onChange }: {
  copy: Copy;
  zh: boolean;
  isEdit: boolean;
  value: SmbStorageFormFields;
  onChange: (patch: Partial<SmbStorageFormFields>) => void;
}) {
  const s = storageCopy(c);
  const t = bilingual(zh);
  return (
    <div className="form-section">
      <strong>{s.connection}</strong>
      <div className="form-grid">
        <TextField
          label={`${s.host} *`} required placeholder="10.0.0.10"
          value={form.host} onChange={(host) => onChange({ host })}
        />
        <TextField
          label={`${s.share} *`} required placeholder="shared"
          value={form.share} onChange={(share) => onChange({ share })}
        />
        <TextField
          label={s.subPath} placeholder={t("可选，例如 team/data", "Optional, e.g. team/data")}
          value={form.sub_path} onChange={(sub_path) => onChange({ sub_path })}
        />
        <TextField
          label={s.domain} placeholder={t("可选，例如 corp.example.com", "Optional, e.g. corp.example.com")}
          value={form.domain} onChange={(domain) => onChange({ domain })}
        />
        <TextField
          label={`${s.username} *`} required autoComplete="off"
          value={form.username} onChange={(username) => onChange({ username })}
        />
        <TextField
          label={`${s.password} *`} required={!isEdit} type="password" autoComplete="new-password"
          placeholder={isEdit ? t("留空则保持原密码", "Leave blank to keep the existing password") : "••••••••••••"}
          value={form.password} onChange={(password) => onChange({ password })}
        />
      </div>
      <p className="muted">{s.smbHint}</p>
    </div>
  );
}
