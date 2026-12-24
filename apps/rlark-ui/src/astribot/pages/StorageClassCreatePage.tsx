import { useState } from "react";
import { AlertCircle, HardDrive, Plus, X } from "lucide-react";
import type { StorageProvider } from "../../data";
import type { Copy } from "../../i18n";
import { useEscape } from "../components/dialogKeyboard";
import { ErrorNotice } from "../components/ErrorNotice";
import { HostPathStorageFields } from "../components/HostPathStorageFields";
import { Modal, ModalHead } from "../components/Modal";
import { S3StorageFields } from "../components/S3StorageFields";
import { SmbStorageFields } from "../components/SmbStorageFields";
import { StorageClusterSelect } from "../components/StorageClusterSelect";
import { TextField } from "../components/TextField";
import { isZh, storageCopy } from "../i18n";
import type { StorageClass, StorageClassFormState, StorageType } from "../lib/storageClass";
import { useStorageForm, useStorageFormOptions, type ProviderOption } from "./useStorageForm";

type StorageStrings = ReturnType<typeof storageCopy>;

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
  zh,
  onClose,
}: {
  isEdit: boolean;
  s: StorageStrings;
  zh: boolean;
  onClose: () => void;
}) {
  return (
    <ModalHead
      className="modal-head storage-create-head"
      closeClass="storage-create-close"
      closeIcon={<X size={18} />}
      zh={zh}
      onClose={onClose}
    >
      <div>
        <span className="eyebrow">
          <HardDrive size={13} />
          {s.eyebrow}
        </span>
        <h2>{isEdit ? s.editStorageClass : s.createTitle}</h2>
        <p>{isEdit ? s.editDesc : s.desc}</p>
      </div>
    </ModalHead>
  );
}

function ProviderSelect({
  value,
  providers,
  s,
  onChange,
}: {
  value: StorageProvider | "";
  providers: ProviderOption[];
  s: StorageStrings;
  onChange: (provider: StorageProvider) => void;
}) {
  const unlisted = value && !providers.some((provider) => provider.value === value);
  return (
    <label>
      {s.provider} *
      <select required value={value} onChange={(e) => onChange(e.target.value as StorageProvider)}>
        <option value="">{s.selectPlaceholder}</option>
        {providers.map((provider, index) => (
          <option key={`${provider.value}-${index}`} value={provider.value}>
            {provider.name}
          </option>
        ))}
        {unlisted && <option value={value}>{value}</option>}
      </select>
    </label>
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
  return (
    <div className="form-section">
      <strong>{s.basicInfo}</strong>
      <div className="form-grid">
        <TextField
          label={`${s.name} *`}
          required
          value={value.name}
          onChange={(e) => onChange({ name: e.target.value })}
          placeholder="ks3"
        >
          {isEdit && <span className="muted">{s.renameHint}</span>}
        </TextField>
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
          <ProviderSelect
            value={value.provider}
            providers={providers}
            s={s}
            onChange={(provider) => onChange({ provider })}
          />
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
  const s = storageCopy(c);
  const Fields = value.type === "smb" ? SmbStorageFields : S3StorageFields;
  return (
    <div className="form-section">
      <strong>{s.connection}</strong>
      <div className="form-grid">
        {value.type === "hostpath" ? (
          <HostPathStorageFields s={s} value={value} onChange={onChange} />
        ) : (
          <Fields copy={c} zh={isZh(c)} isEdit={isEdit} value={value} onChange={onChange} />
        )}
      </div>
      {value.type === "smb" && <p className="muted">{s.smbHint}</p>}
    </div>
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

function StorageFormActions({
  isEdit,
  submitting,
  s,
  onCancel,
}: {
  isEdit: boolean;
  submitting: boolean;
  s: StorageStrings;
  onCancel: () => void;
}) {
  return (
    <div className="form-actions">
      <button type="button" className="secondary-button" onClick={onCancel}>
        {s.cancel}
      </button>
      <button type="submit" className="primary-button" disabled={submitting}>
        <Plus size={17} />
        {submitButtonLabel(submitting, isEdit, s)}
      </button>
    </div>
  );
}

function StorageFields({
  copy: c,
  isEdit,
  form,
  clustersMenu,
  onChange,
}: {
  copy: Copy;
  isEdit: boolean;
  form: StorageClassFormState;
  clustersMenu: { open: boolean; setOpen: (open: boolean) => void };
  onChange: (patch: Partial<StorageClassFormState>) => void;
}) {
  const s = storageCopy(c);
  const { providers, clusters, errors } = useStorageFormOptions();
  return (
    <>
      <StorageBasicFields isEdit={isEdit} s={s} value={form} providers={providers} onChange={onChange} />
      <StorageClusterSelect
        selected={form.clusters}
        options={clusters}
        open={clustersMenu.open}
        s={s}
        onToggleOpen={() => clustersMenu.setOpen(!clustersMenu.open)}
        onClose={() => clustersMenu.setOpen(false)}
        onChange={(selected) => onChange({ clusters: selected })}
      />
      {errors.map((error) => (
        <ErrorNotice key={error} message={error} />
      ))}
      <StorageConnectionFields copy={c} isEdit={isEdit} value={form} onChange={onChange} />
      <div className="form-section">
        <label>
          {s.description}
          <textarea
            value={form.description}
            onChange={(e) => onChange({ description: e.target.value })}
            placeholder={s.descriptionPlaceholder}
            rows={3}
          />
        </label>
      </div>
    </>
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
  const isEdit = Boolean(initialStorageClass);
  const { form, patchForm, submitting, error, dismissError, submit } = useStorageForm(
    initialStorageClass,
    s,
    () => {
      onCreated?.();
      onBack();
    },
  );
  const [clustersMenuOpen, setClustersMenuOpen] = useState(false);

  useEscape(() => {
    if (clustersMenuOpen) setClustersMenuOpen(false);
    else if (!submitting) onBack();
  }, false);

  return (
    // Keep backdrop clicks from discarding unsaved form input; close via button or Escape.
    <Modal backdropClass="storage-create-backdrop" className="storage-create-modal">
      <StorageFormHead isEdit={isEdit} s={s} zh={isZh(c)} onClose={onBack} />
      <form onSubmit={submit} className="storage-create-form">
        <StorageFields
          copy={c}
          isEdit={isEdit}
          form={form}
          clustersMenu={{ open: clustersMenuOpen, setOpen: setClustersMenuOpen }}
          onChange={patchForm}
        />
        {error && <StorageFormError message={error} s={s} onDismiss={dismissError} />}
        <StorageFormActions isEdit={isEdit} submitting={submitting} s={s} onCancel={onBack} />
      </form>
    </Modal>
  );
}
