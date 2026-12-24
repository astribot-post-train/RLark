import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../../api";
import { clustersApi, storageClassesApi } from "../../backend";
import type { ClusterSummary } from "../../types";
import { useAbortableRead } from "../components/useAbortableRead";
import { useAction } from "../components/useAction";
import type { storageCopy } from "../i18n";
import {
  storageClassPayload,
  storageClassToForm,
  type StorageClass,
  type StorageClassFormState,
} from "../lib/storageClass";

type StorageStrings = ReturnType<typeof storageCopy>;
export type ProviderOption = { name: string; value: string };
// What the Gateway answers when fields are missing; another failure has another code or a plain text.
type RequiredFieldsBody = { code: "STORAGE_CLASS_REQUIRED_FIELDS"; details: { fields: string[] } };

function storageClassSubmissionError(
  error: unknown,
  s: StorageStrings,
  fallback: string,
) {
  if (!(error instanceof ApiError)) return fallback;

  const body = error.body as RequiredFieldsBody | undefined;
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
    const labels = body.details.fields
      .filter((field) => field in labelMap)
      .map((field) => labelMap[field]);
    if (labels.length > 0) return s.requiredFields(labels);
  }

  return error.message || fallback;
}

// What is typed for a new storage, or for the edited one, and its submission.
export function useStorageForm(
  edited: StorageClass | undefined,
  s: StorageStrings,
  onSaved: () => void,
) {
  const [form, setForm] = useState<StorageClassFormState>(() => storageClassToForm(edited));
  const { pending, error, setError, run } = useAction((reason) =>
    storageClassSubmissionError(reason, s, edited ? s.saveFailed : s.createFailed),
  );

  // The list can switch to another storage while the dialog stays mounted.
  useEffect(() => {
    setForm(storageClassToForm(edited));
  }, [edited]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    return run(async () => {
      const payload = storageClassPayload(form);
      if (edited) await storageClassesApi.update(edited.name, payload);
      else await storageClassesApi.create(payload);
      onSaved();
    });
  };

  return {
    form,
    patchForm: (patch: Partial<StorageClassFormState>) => setForm({ ...form, ...patch }),
    submitting: pending,
    error,
    dismissError: () => setError(""),
    submit,
  };
}

// The items of one choice list, read when the form opens.
function useOptions<T>(list: () => Promise<T[]>) {
  const [items, setItems] = useState<T[]>([]);
  const { error } = useAbortableRead(
    async (signal) => {
      const latest = await list();
      if (!signal.aborted) setItems(latest);
    },
    [],
  );
  return { items, error };
}

// What the form offers to choose from. A list that cannot be read stays empty and says so; the other is still offered.
export function useStorageFormOptions() {
  // Providers must use the backend canonical names so rclone recognizes them.
  const providers = useOptions<ProviderOption>(storageClassesApi.providers);
  const clusters = useOptions<ClusterSummary>(clustersApi.list<ClusterSummary>);
  return {
    providers: providers.items,
    clusters: clusters.items,
    errors: [...new Set([providers.error, clusters.error])],
  };
}
