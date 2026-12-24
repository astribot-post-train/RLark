import type { Copy } from "../../i18n";
import { bilingual, storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";
import { TextField } from "./TextField";

interface S3StorageFieldsProps {
  copy: Copy;
  zh: boolean;
  isEdit: boolean;
  value: StorageClassFormState;
  onChange: (patch: Partial<StorageClassFormState>) => void;
}

/** Connection and mount fields of an S3-compatible storage class. */
export function S3StorageFields({ copy: c, zh, isEdit, value: form, onChange }: S3StorageFieldsProps) {
  const s = storageCopy(c);
  const t = bilingual(zh);
  const endpointFallback = form.endpoint || "https://s3.amazonaws.com";

  return (
    <div className="form-section">
      <strong>{s.connection}</strong>
      <div className="form-grid">
        <TextField
          label={`${s.endpoint} *`} required placeholder="https://s3.amazonaws.com"
          value={form.endpoint} onChange={(e) => onChange({ endpoint: e.target.value })}
        />
        <TextField
          label={s.mountEndpoint} placeholder={endpointFallback}
          value={form.mount_endpoint} onChange={(e) => onChange({ mount_endpoint: e.target.value })}
        >
          <span className="muted">{s.mountEndpointHint}</span>
        </TextField>
        {form.clusters.length > 0 && (
          <fieldset className="field">
            <legend>{s.clusterEndpoints}</legend>
            {form.clusters.map((cluster) => (
              <TextField
                key={cluster} label={cluster} aria-label={`${s.clusterEndpoints} ${cluster}`}
                placeholder={form.mount_endpoint || endpointFallback}
                value={form.cluster_mount_endpoints[cluster] ?? ""}
                onChange={(e) => onChange({ cluster_mount_endpoints: { ...form.cluster_mount_endpoints, [cluster]: e.target.value } })}
              />
            ))}
            <span className="muted">{s.clusterEndpointsHint}</span>
          </fieldset>
        )}
        <TextField
          label={`${s.region} *`} required placeholder="us-east-1"
          value={form.region} onChange={(e) => onChange({ region: e.target.value })}
        />
        <TextField
          label={`${s.bucket} *`} required placeholder="my-bucket"
          value={form.bucket} onChange={(e) => onChange({ bucket: e.target.value })}
        />
        <TextField
          label={s.prefix} placeholder="ks3-regular"
          value={form.prefix} onChange={(e) => onChange({ prefix: e.target.value })}
        >
          <span className="muted">{s.prefixHint}</span>
        </TextField>
        <S3MountFields copy={c} zh={zh} value={form} onChange={onChange} />
        <label>
          {s.pathStyle}
          <input type="checkbox" checked={form.path_style} onChange={(e) => onChange({ path_style: e.target.checked })} />
        </label>
        <TextField
          label={`${s.accessKeyId} *`} required={!isEdit} autoComplete="off"
          placeholder={isEdit ? t("留空则保持原 Access Key ID", "Leave blank to keep the existing Access Key ID") : "AKIAIOSFODNN7EXAMPLE"}
          value={form.access_key_id} onChange={(e) => onChange({ access_key_id: e.target.value })}
        />
        <TextField
          label={`${s.accessKeySecret} *`} required={!isEdit} type="password" autoComplete="new-password"
          placeholder={isEdit ? t("留空则保持原密钥", "Leave blank to keep the existing secret") : "••••••••••••"}
          value={form.access_key_secret} onChange={(e) => onChange({ access_key_secret: e.target.value })}
        />
      </div>
    </div>
  );
}

// How the bucket is mounted: the profile, the options over it, and the write cache, which an archive never has.
function S3MountFields({ copy: c, zh, value: form, onChange }: Omit<S3StorageFieldsProps, "isEdit">) {
  const s = storageCopy(c);
  const t = bilingual(zh);
  const chooseProfile = (profile: StorageClassFormState["mount_profile"]) =>
    onChange({ mount_profile: profile, vfs_cache_mode: profile === "archive" ? "off" : form.vfs_cache_mode });
  return (
    <>
      <label className="field">
        {t("挂载配置", "Mount profile")}
        <select value={form.mount_profile} onChange={(e) => chooseProfile(e.target.value as StorageClassFormState["mount_profile"])}>
          <option value="default">{t("默认（兼容现有配置）", "Default (compatible)")}</option>
          <option value="read">{t("只读", "Read only")}</option>
          <option value="archive">{t("归档（关闭写缓存）", "Archive (write cache off)")}</option>
        </select>
      </label>
      <label className="field">
        {t("挂载选项覆盖（每行一项）", "Mount option overrides (one per line)")}
        <textarea
          value={form.mount_options.join("\n")}
          onChange={(e) => onChange({ mount_options: e.target.value.split("\n") })}
          placeholder={"tpslimit=2\nlow-level-retries=10"}
        />
        <span className="muted">
          {t("仅新挂载生效；支持的选项由服务端校验。", "Applies to new mounts; supported options are validated by the server.")}
        </span>
      </label>
      <label>
        {s.vfsCacheMode}
        <select
          value={form.vfs_cache_mode}
          disabled={form.mount_profile === "archive"}
          onChange={(e) => onChange({ vfs_cache_mode: e.target.value as StorageClassFormState["vfs_cache_mode"] })}
        >
          <option value="off">{s.vfsCacheModeOff}</option>
          <option value="writes">{s.vfsCacheModeWrites}</option>
        </select>
      </label>
    </>
  );
}
