import { useEffect, useState, type FormEvent } from "react";
import { ApiError, errorMessage } from "../../api";
import { clustersApi, storageClassesApi } from "../../backend";
import type { ClusterSummary } from "../../types";
import type { storageCopy } from "../i18n";
import {
  storageClassPayload,
  storageClassToForm,
  type StorageClass,
  type StorageClassFormState,
} from "../lib/storageClass";

type StorageStrings = ReturnType<typeof storageCopy>;
export type ProviderOption = { name: string; value: string };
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

// What is typed for a new storage, or for the edited one, and its submission.
export function useStorageForm(
  edited: StorageClass | undefined,
  s: StorageStrings,
  onSaved: () => void,
) {
  const [form, setForm] = useState<StorageClassFormState>(() => storageClassToForm(edited));
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  // The list can switch to another storage while the dialog stays mounted.
  useEffect(() => {
    setForm(storageClassToForm(edited));
  }, [edited]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setSubmitting(true);
    setError("");
    const payload = storageClassPayload(form);
    try {
      if (edited) await storageClassesApi.update(edited.name, payload);
      else await storageClassesApi.create(payload);
      onSaved();
    } catch (reason) {
      setError(storageClassSubmissionError(reason, s, edited ? s.saveFailed : s.createFailed));
    } finally {
      setSubmitting(false);
    }
  };

  return {
    form,
    patchForm: (patch: Partial<StorageClassFormState>) => setForm({ ...form, ...patch }),
    submitting,
    error,
    dismissError: () => setError(""),
    submit,
  };
}

export function useStorageFormOptions() {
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
