import { useEffect, useRef, useState, type FormEvent } from "react";
import { AlertCircle, ChevronRight, HardDrive, Plus, X } from "lucide-react";
import { ApiError, errorMessage } from "../../api";
import { clustersApi, storageClassesApi } from "../../backend";
import type { StorageProvider } from "../../data";
import { copy, type Copy } from "../../i18n";
import { useEscape } from "../components/dialogKeyboard";
import { S3StorageFields } from "../components/S3StorageFields";
import { SmbStorageFields } from "../components/SmbStorageFields";
import { storageCopy } from "../i18n";
import {
  storageClassPayload,
  storageClassToForm,
  type StorageClass,
  type StorageClassFormState,
  type StorageType,
} from "../lib/storageClass";

type ProviderOption = { name: string; value: string };
type ClusterOption = { id: string; name: string };
type GatewayErrorBody = { code?: string; details?: { fields?: string[] } };

function storageClassSubmissionError(
  error: unknown,
  s: ReturnType<typeof storageCopy>,
  fallback: string,
) {
  if (!(error instanceof ApiError)) return fallback;

  const body = error.body as GatewayErrorBody | undefined;
  if (body?.code === "STORAGE_CLASS_REQUIRED_FIELDS") {
    const labelMap: Record<string, string> = {
      name: s.name,
      bucket: s.bucket,
      access_key_secret: s.accessKeySecret,
      host: s.host,
      share: s.share,
      username: s.username,
      password: s.password,
    };
    const labels = (body.details?.fields ?? [])
      .filter((field) => field in labelMap)
      .map((field) => labelMap[field]);
    if (labels.length > 0) return s.requiredFields(labels);
  }

  return errorMessage(error.body) || error.message || fallback;
}

function submitButtonLabel(
  submitting: boolean,
  isEdit: boolean,
  s: ReturnType<typeof storageCopy>,
): string {
  if (submitting) return isEdit ? s.saving : s.creating;
  return isEdit ? s.saveChanges : s.createBtn;
}

function StorageClusterSelect({
  selected,
  options,
  open,
  s,
  onToggleOpen,
  onClose,
  onChange,
}: {
  selected: string[];
  options: ClusterOption[];
  open: boolean;
  s: ReturnType<typeof storageCopy>;
  onToggleOpen: () => void;
  onClose: () => void;
  onChange: (clusters: string[]) => void;
}) {
  const menuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const handlePointerDown = (event: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(event.target as Node)) {
        onClose();
      }
    };
    document.addEventListener("pointerdown", handlePointerDown);
    return () => document.removeEventListener("pointerdown", handlePointerDown);
  }, [onClose]);

  const countLabel =
    selected.length === 0 ? s.selectClusters : s.selectedClustersCount(selected.length);
  const allIDs = Array.from(new Set([...options.map((c) => c.id), ...selected])).sort();

  return (
    <div className="form-section">
      <strong>{s.associatedClusters}</strong>
      <div className="registry-cluster-select" ref={menuRef}>
        <button
          type="button"
          className="registry-cluster-trigger"
          aria-expanded={open}
          aria-haspopup="listbox"
          onClick={onToggleOpen}
        >
          <span>{countLabel}</span>
          <ChevronRight size={16} className={open ? "open" : ""} />
        </button>
        {open && (
          <div className="registry-cluster-options" role="listbox">
            {allIDs.map((id) => {
              const option = options.find((cluster) => cluster.id === id);
              const checked = selected.includes(id);
              return (
                <label key={id} className={checked ? "active" : ""}>
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={() =>
                      onChange(
                        checked
                          ? selected.filter((cluster) => cluster !== id)
                          : [...selected, id].sort(),
                      )
                    }
                  />
                  <span>
                    <strong>{option?.name || id}</strong>
                  </span>
                </label>
              );
            })}
            {options.length === 0 && selected.length === 0 && <p>{s.noClustersAvailable}</p>}
          </div>
        )}
      </div>
    </div>
  );
}

export function StorageClassCreatePage({
  copy: c,
  onBack,
  onCreated,
  initialStorageClass,
}: {
  copy: Copy;
  onBack: () => void;
  onCreated?: () => void;
  initialStorageClass?: StorageClass;
}) {
  const s = storageCopy(c);
  const zh = c === copy.zh;
  const isEdit = Boolean(initialStorageClass);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [form, setForm] = useState<StorageClassFormState>(() =>
    storageClassToForm(initialStorageClass),
  );
  const [providerOptions, setProviderOptions] = useState<ProviderOption[]>([]);
  const [clusterOptions, setClusterOptions] = useState<ClusterOption[]>([]);
  const [clustersMenuOpen, setClustersMenuOpen] = useState(false);

  useEffect(() => {
    setForm(storageClassToForm(initialStorageClass));
  }, [initialStorageClass]);

  // Providers must use the backend canonical names so rclone recognizes them.
  useEffect(() => {
    let cancelled = false;
    Promise.all([
      storageClassesApi.providers().catch(() => []),
      clustersApi.list<{ id?: string; name?: string }>().catch(() => []),
    ]).then(([providers, clusters]) => {
      if (cancelled) return;
      setProviderOptions(
        providers
          .map((provider) => ({
            name: provider.name ?? provider.value ?? "",
            value: provider.value ?? "",
          }))
          .filter((provider) => provider.value),
      );
      setClusterOptions(
        clusters
          .map((cluster) => {
            const id = cluster.id || cluster.name || "";
            return { id, name: cluster.name || id };
          })
          .filter((cluster) => cluster.id),
      );
    });
    return () => {
      cancelled = true;
    };
  }, []);

  useEscape(() => {
    if (clustersMenuOpen) setClustersMenuOpen(false);
    else if (!submitting) onBack();
  }, false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setError("");
    const payload = storageClassPayload(form);
    try {
      if (isEdit) await storageClassesApi.update(initialStorageClass!.name, payload);
      else await storageClassesApi.create(payload);
      onCreated?.();
      onBack();
    } catch (err) {
      setError(storageClassSubmissionError(err, s, isEdit ? s.saveFailed : s.createFailed));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    // Keep backdrop clicks from discarding unsaved form input; close via button or Escape.
    <div className="modal-backdrop storage-create-backdrop">
      <div className="modal storage-create-modal" role="dialog" aria-modal="true">
        <div className="modal-head storage-create-head">
          <div>
            <span className="eyebrow">
              <HardDrive size={13} />
              {s.eyebrow}
            </span>
            <h2>{isEdit ? s.editStorageClass : s.createTitle}</h2>
            <p>{isEdit ? s.editDesc : s.desc}</p>
          </div>
          <button
            type="button"
            className="icon-button storage-create-close"
            aria-label={s.close}
            onClick={onBack}
          >
            <X size={18} />
          </button>
        </div>
        <form onSubmit={handleSubmit} className="storage-create-form">
          <div className="form-section">
            <strong>{s.basicInfo}</strong>
            <div className="form-grid">
              <label>
                {s.name} *
                <input
                  required
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder="ks3"
                />
                {isEdit && <span className="muted">{s.renameHint}</span>}
              </label>
              <label>
                {s.type} *
                <select
                  required
                  disabled={isEdit}
                  value={form.type}
                  onChange={(e) => setForm({ ...form, type: e.target.value as StorageType })}
                >
                  <option value="s3">{s.typeS3}</option>
                  <option value="smb">{s.typeSMB}</option>
                  <option value="hostpath">{s.typeHostPath}</option>
                </select>
              </label>
              {form.type === "s3" && (
                <label>
                  {s.provider} *
                  <select
                    required
                    value={form.provider}
                    onChange={(e) =>
                      setForm({ ...form, provider: e.target.value as StorageProvider })
                    }
                  >
                    <option value="">{s.selectPlaceholder}</option>
                    {providerOptions.map((p, index) => (
                      <option key={`${p.value}-${index}`} value={p.value}>
                        {p.name}
                      </option>
                    ))}
                    {form.provider && !providerOptions.some((p) => p.value === form.provider) && (
                      <option value={form.provider}>{form.provider}</option>
                    )}
                  </select>
                </label>
              )}
            </div>
          </div>

          <StorageClusterSelect
            selected={form.clusters}
            options={clusterOptions}
            open={clustersMenuOpen}
            s={s}
            onToggleOpen={() => setClustersMenuOpen((open) => !open)}
            onClose={() => setClustersMenuOpen(false)}
            onChange={(clusters) => setForm({ ...form, clusters })}
          />

          {form.type === "smb" && (
            <SmbStorageFields
              copy={c}
              zh={zh}
              isEdit={isEdit}
              value={form}
              onChange={(patch) => setForm({ ...form, ...patch })}
            />
          )}
          {form.type === "hostpath" && (
            <div className="form-section">
              <strong>{s.connection}</strong>
              <div className="form-grid">
                <label>
                  {s.hostPath} *
                  <input
                    required
                    value={form.path}
                    onChange={(e) => setForm({ ...form, path: e.target.value })}
                    placeholder="/mnt/xc_kpfs/regular/post_train"
                  />
                  <span className="muted">{s.hostPathHint}</span>
                </label>
                <label className="field">
                  {s.fsType}
                  <input
                    value={form.fs_type}
                    onChange={(e) => setForm({ ...form, fs_type: e.target.value })}
                    placeholder="kingstorage"
                  />
                  <span className="muted">{s.fsTypeHint}</span>
                </label>
              </div>
            </div>
          )}
          {form.type === "s3" && (
            <S3StorageFields
              copy={c}
              zh={zh}
              isEdit={isEdit}
              value={form}
              onChange={(patch) => setForm({ ...form, ...patch })}
            />
          )}
          <div className="form-section">
            <label>
              {s.description}
              <textarea
                value={form.description}
                onChange={(e) => setForm({ ...form, description: e.target.value })}
                placeholder={s.descriptionPlaceholder}
                rows={3}
              />
            </label>
          </div>
          {error && (
            <div className="storage-create-error" role="alert">
              <AlertCircle size={18} aria-hidden="true" />
              <span>{error}</span>
              <button
                type="button"
                className="storage-create-error-close"
                aria-label={s.dismissError}
                onClick={() => setError("")}
              >
                <X size={16} aria-hidden="true" />
              </button>
            </div>
          )}
          <div className="form-actions">
            <button type="button" className="secondary-button" onClick={onBack}>
              {s.cancel}
            </button>
            <button type="submit" className="primary-button" disabled={submitting}>
              <Plus size={17} />
              {submitButtonLabel(submitting, isEdit, s)}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
