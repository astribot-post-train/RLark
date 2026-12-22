import type { Copy } from "../../i18n";
import { bilingual, storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";
import { StorageTextField } from "./StorageTextField";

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
        <StorageTextField
          label={`${s.endpoint} *`} required placeholder="https://s3.amazonaws.com"
          value={form.endpoint} onChange={(endpoint) => onChange({ endpoint })}
        />
        <StorageTextField
          label={s.mountEndpoint} hint={s.mountEndpointHint} placeholder={endpointFallback}
          value={form.mount_endpoint} onChange={(mount_endpoint) => onChange({ mount_endpoint })}
        />
        {form.clusters.length > 0 && (
          <fieldset className="field">
            <legend>{s.clusterEndpoints}</legend>
            {form.clusters.map((cluster) => (
              <StorageTextField
                key={cluster} label={cluster} aria-label={`${s.clusterEndpoints} ${cluster}`}
                placeholder={form.mount_endpoint || endpointFallback}
                value={form.cluster_mount_endpoints[cluster] ?? ""}
                onChange={(endpoint) => onChange({ cluster_mount_endpoints: { ...form.cluster_mount_endpoints, [cluster]: endpoint } })}
              />
            ))}
            <span className="muted">{s.clusterEndpointsHint}</span>
          </fieldset>
        )}
        <StorageTextField
          label={`${s.region} *`} required placeholder="us-east-1"
          value={form.region} onChange={(region) => onChange({ region })}
        />
        <StorageTextField
          label={`${s.bucket} *`} required placeholder="my-bucket"
          value={form.bucket} onChange={(bucket) => onChange({ bucket })}
        />
        <StorageTextField
          label={s.prefix} hint={s.prefixHint} placeholder="ks3-regular"
          value={form.prefix} onChange={(prefix) => onChange({ prefix })}
        />
        <S3MountFields copy={c} zh={zh} value={form} onChange={onChange} />
        <label>
          {s.pathStyle}
          <input type="checkbox" checked={form.path_style} onChange={(e) => onChange({ path_style: e.target.checked })} />
        </label>
        <StorageTextField
          label={`${s.accessKeyId} *`} required={!isEdit} autoComplete="off"
          placeholder={isEdit ? t("留空则保持原 Access Key ID", "Leave blank to keep the existing Access Key ID") : "AKIAIOSFODNN7EXAMPLE"}
          value={form.access_key_id} onChange={(access_key_id) => onChange({ access_key_id })}
        />
        <StorageTextField
          label={`${s.accessKeySecret} *`} required={!isEdit} type="password" autoComplete="new-password"
          placeholder={isEdit ? t("留空则保持原密钥", "Leave blank to keep the existing secret") : "••••••••••••"}
          value={form.access_key_secret} onChange={(access_key_secret) => onChange({ access_key_secret })}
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
