import { useEffect, useState, type FormEvent } from "react";
import { AlertCircle, HardDrive, Plus, X } from "lucide-react";
import { ApiError, errorMessage } from "../../api";
import { clustersApi, storageClassesApi } from "../../backend";
import type { StorageProvider } from "../../data";
import { copy, type Copy } from "../../i18n";
import type { ClusterSummary } from "../../types";
import { useEscape } from "../components/dialogKeyboard";
import { HostPathStorageFields } from "../components/HostPathStorageFields";
import { S3StorageFields } from "../components/S3StorageFields";
import { SmbStorageFields } from "../components/SmbStorageFields";
import { StorageClusterSelect } from "../components/StorageClusterSelect";
import { storageCopy } from "../i18n";
import {
  storageClassPayload,
  storageClassToForm,
  type StorageClass,
  type StorageClassFormState,
  type StorageType,
} from "../lib/storageClass";

type StorageStrings = ReturnType<typeof storageCopy>;
type ProviderOption = { name: string; value: string };
type GatewayErrorBody = { code?: string; details?: { fields?: string[] } };

function storageClassSubmissionError(
  error: unknown,
  s: StorageStrings,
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
  s: StorageStrings,
): string {
  if (submitting) return isEdit ? s.saving : s.creating;
  return isEdit ? s.saveChanges : s.createBtn;
}

function StorageFormHead({
  isEdit,
  s,
  onClose,
}: {
  isEdit: boolean;
  s: StorageStrings;
  onClose: () => void;
}) {
  return (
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
        onClick={onClose}
      >
        <X size={18} />
      </button>
    </div>
  );
}

function StorageBasicFields({
  isEdit,
  s,
  value,
  providers,
  onChange,
}: {
  isEdit: boolean;
  s: StorageStrings;
  value: StorageClassFormState;
  providers: ProviderOption[];
  onChange: (patch: Partial<StorageClassFormState>) => void;
}) {
  const unlistedProvider =
    value.provider && !providers.some((provider) => provider.value === value.provider);
  return (
    <div className="form-section">
      <strong>{s.basicInfo}</strong>
      <div className="form-grid">
        <label>
          {s.name} *
          <input
            required
            value={value.name}
            onChange={(e) => onChange({ name: e.target.value })}
            placeholder="ks3"
          />
          {isEdit && <span className="muted">{s.renameHint}</span>}
        </label>
        <label>
          {s.type} *
          <select
            required
            disabled={isEdit}
            value={value.type}
            onChange={(e) => onChange({ type: e.target.value as StorageType })}
          >
            <option value="s3">{s.typeS3}</option>
            <option value="smb">{s.typeSMB}</option>
            <option value="hostpath">{s.typeHostPath}</option>
          </select>
        </label>
        {value.type === "s3" && (
          <label>
            {s.provider} *
            <select
              required
              value={value.provider}
              onChange={(e) => onChange({ provider: e.target.value as StorageProvider })}
            >
              <option value="">{s.selectPlaceholder}</option>
              {providers.map((provider, index) => (
                <option key={`${provider.value}-${index}`} value={provider.value}>
                  {provider.name}
                </option>
              ))}
              {unlistedProvider && <option value={value.provider}>{value.provider}</option>}
            </select>
          </label>
        )}
      </div>
    </div>
  );
}

function StorageConnectionFields({
  copy: c,
  isEdit,
  value,
  onChange,
}: {
  copy: Copy;
  isEdit: boolean;
  value: StorageClassFormState;
  onChange: (patch: Partial<StorageClassFormState>) => void;
}) {
  if (value.type === "hostpath") {
    return <HostPathStorageFields s={storageCopy(c)} value={value} onChange={onChange} />;
  }
  const Fields = value.type === "smb" ? SmbStorageFields : S3StorageFields;
  return (
    <Fields copy={c} zh={c === copy.zh} isEdit={isEdit} value={value} onChange={onChange} />
  );
}

function StorageFormError({
  message,
  s,
  onDismiss,
}: {
  message: string;
  s: StorageStrings;
  onDismiss: () => void;
}) {
  return (
    <div className="storage-create-error" role="alert">
      <AlertCircle size={18} aria-hidden="true" />
      <span>{message}</span>
      <button
        type="button"
        className="storage-create-error-close"
        aria-label={s.dismissError}
        onClick={onDismiss}
      >
        <X size={16} aria-hidden="true" />
      </button>
    </div>
  );
}

function useStorageFormOptions() {
  const [providers, setProviders] = useState<ProviderOption[]>([]);
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  // Providers must use the backend canonical names so rclone recognizes them.
  useEffect(() => {
    let cancelled = false;
    void Promise.all([
      storageClassesApi.providers().catch(() => []),
      clustersApi.list<ClusterSummary>().catch(() => []),
    ]).then(([listedProviders, listedClusters]) => {
      if (cancelled) return;
      setProviders(listedProviders);
      setClusters(listedClusters);
    });
    return () => {
      cancelled = true;
    };
  }, []);
  return { providers, clusters };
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
  const isEdit = Boolean(initialStorageClass);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [form, setForm] = useState<StorageClassFormState>(() =>
    storageClassToForm(initialStorageClass),
  );
  const { providers, clusters } = useStorageFormOptions();
  const [clustersMenuOpen, setClustersMenuOpen] = useState(false);
  const patchForm = (patch: Partial<StorageClassFormState>) => setForm({ ...form, ...patch });

  // The list can switch to another storage while the dialog stays mounted.
  useEffect(() => {
    setForm(storageClassToForm(initialStorageClass));
  }, [initialStorageClass]);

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
        <StorageFormHead isEdit={isEdit} s={s} onClose={onBack} />
        <form onSubmit={handleSubmit} className="storage-create-form">
          <StorageBasicFields
            isEdit={isEdit}
            s={s}
            value={form}
            providers={providers}
            onChange={patchForm}
          />
          <StorageClusterSelect
            selected={form.clusters}
            options={clusters}
            open={clustersMenuOpen}
            s={s}
            onToggleOpen={() => setClustersMenuOpen((open) => !open)}
            onClose={() => setClustersMenuOpen(false)}
            onChange={(selected) => patchForm({ clusters: selected })}
          />
          <StorageConnectionFields copy={c} isEdit={isEdit} value={form} onChange={patchForm} />
          <div className="form-section">
            <label>
              {s.description}
              <textarea
                value={form.description}
                onChange={(e) => patchForm({ description: e.target.value })}
                placeholder={s.descriptionPlaceholder}
                rows={3}
              />
            </label>
          </div>
          {error && <StorageFormError message={error} s={s} onDismiss={() => setError("")} />}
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
