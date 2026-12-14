import type { Copy } from "../../i18n";
import { storageCopy } from "../i18n";
import type { StorageClassFormState } from "../lib/storageClass";

export function S3StorageFields({
  copy: c,
  zh,
  isEdit,
  value: form,
  onChange,
}: {
  copy: Copy;
  zh: boolean;
  isEdit: boolean;
  value: StorageClassFormState;
  onChange: (patch: Partial<StorageClassFormState>) => void;
}) {
  const s = storageCopy(c);
  const endpointFallback = form.endpoint || "https://s3.amazonaws.com";

  return (
    <div className="form-section">
      <strong>{s.connection}</strong>
      <div className="form-grid">
        <label>
          {s.endpoint} *
          <input
            required
            value={form.endpoint}
            onChange={(e) => onChange({ endpoint: e.target.value })}
            placeholder="https://s3.amazonaws.com"
          />
        </label>
        <label>
          {s.mountEndpoint}
          <input
            value={form.mount_endpoint}
            onChange={(e) => onChange({ mount_endpoint: e.target.value })}
            placeholder={endpointFallback}
          />
          <span className="muted">{s.mountEndpointHint}</span>
        </label>
        {form.clusters.length > 0 && (
          <fieldset className="field">
            <legend>{s.clusterEndpoints}</legend>
            {form.clusters.map((cluster) => (
              <label key={cluster}>
                {cluster}
                <input
                  aria-label={`${s.clusterEndpoints} ${cluster}`}
                  value={form.cluster_mount_endpoints[cluster] ?? ""}
                  onChange={(e) =>
                    onChange({
                      cluster_mount_endpoints: {
                        ...form.cluster_mount_endpoints,
                        [cluster]: e.target.value,
                      },
                    })
                  }
                  placeholder={form.mount_endpoint || endpointFallback}
                />
              </label>
            ))}
            <span className="muted">{s.clusterEndpointsHint}</span>
          </fieldset>
        )}
        <label>
          {s.region} *
          <input
            required
            value={form.region}
            onChange={(e) => onChange({ region: e.target.value })}
            placeholder="us-east-1"
          />
        </label>
        <label>
          {s.bucket} *
          <input
            required
            value={form.bucket}
            onChange={(e) => onChange({ bucket: e.target.value })}
            placeholder="my-bucket"
          />
        </label>
        <label>
          {s.prefix}
          <input
            value={form.prefix}
            onChange={(e) => onChange({ prefix: e.target.value })}
            placeholder="ks3-regular"
          />
          <span className="muted">{s.prefixHint}</span>
        </label>
        <label className="field">
          {zh ? "挂载配置" : "Mount profile"}
          <select
            value={form.mount_profile}
            onChange={(e) => {
              const profile = e.target.value as "default" | "read" | "archive";
              onChange({
                mount_profile: profile,
                vfs_cache_mode:
                  profile === "archive" ? "off" : form.vfs_cache_mode,
              });
            }}
          >
            <option value="default">
              {zh ? "默认（兼容现有配置）" : "Default (compatible)"}
            </option>
            <option value="read">{zh ? "只读" : "Read only"}</option>
            <option value="archive">
              {zh ? "归档（关闭写缓存）" : "Archive (write cache off)"}
            </option>
          </select>
        </label>
        <label className="field">
          {zh
            ? "挂载选项覆盖（每行一项）"
            : "Mount option overrides (one per line)"}
          <textarea
            value={form.mount_options.join("\n")}
            onChange={(e) =>
              onChange({ mount_options: e.target.value.split("\n") })
            }
            placeholder={"tpslimit=2\nlow-level-retries=10"}
          />
          <span className="muted">
            {zh
              ? "仅新挂载生效；支持的选项由服务端校验。"
              : "Applies to new mounts; supported options are validated by the server."}
          </span>
        </label>
        <label>
          {s.vfsCacheMode}
          <select
            value={form.vfs_cache_mode}
            disabled={form.mount_profile === "archive"}
            onChange={(e) =>
              onChange({
                vfs_cache_mode: e.target.value as "off" | "writes",
              })
            }
          >
            <option value="off">{s.vfsCacheModeOff}</option>
            <option value="writes">{s.vfsCacheModeWrites}</option>
          </select>
        </label>
        <label>
          {s.pathStyle}
          <input
            type="checkbox"
            checked={form.path_style}
            onChange={(e) => onChange({ path_style: e.target.checked })}
          />
        </label>
        <label>
          {s.accessKeyId} *
          <input
            required={!isEdit}
            autoComplete="off"
            value={form.access_key_id}
            onChange={(e) => onChange({ access_key_id: e.target.value })}
            placeholder={
              isEdit
                ? zh
                  ? "留空则保持原 Access Key ID"
                  : "Leave blank to keep the existing Access Key ID"
                : "AKIAIOSFODNN7EXAMPLE"
            }
          />
        </label>
        <label>
          {s.accessKeySecret} *
          <input
            required={!isEdit}
            type="password"
            autoComplete="new-password"
            value={form.access_key_secret}
            onChange={(e) => onChange({ access_key_secret: e.target.value })}
            placeholder={
              isEdit
                ? zh
                  ? "留空则保持原密钥"
                  : "Leave blank to keep the existing secret"
                : "••••••••••••"
            }
          />
        </label>
      </div>
    </div>
  );
}
