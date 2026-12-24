import { useCallback, useState } from "react";
import { useAbortableRead } from "../components/useAbortableRead";
import { registryBrowseApi, registryError } from "../registryApi";
import { forEachLimited } from "../lib/forEachLimited";
import type { RepositoryPreview } from "../lib/registryRows";

// One page of a registry's repositories, and the first page of each one's tags as they come in.
export function useRegistryRepositories(registryID: string, zh: boolean) {
  const [page, setPage] = useState<{ items: string[]; next: string } | null>(null);
  const [cursor, setCursor] = useState("");
  const [readAt, setReadAt] = useState(() => Date.now());
  const [previews, setPreviews] = useState<Record<string, RepositoryPreview>>({});

  const setPreview = useCallback((name: string, preview: RepositoryPreview) => {
    setPreviews((current) => ({ ...current, [name]: preview }));
  }, []);

  const readPreviews = (names: string[], signal: AbortSignal) =>
    forEachLimited(names, 4, signal, async (name) => {
      const preview = await registryBrowseApi.tagDetails(registryID, name, "", signal).then(
        (tagPage) => ({ page: tagPage }),
        (err: unknown) => ({ error: err }),
      );
      if (!signal.aborted) setPreview(name, preview);
    });

  const { loading, error, reload } = useAbortableRead(
    async (signal) => {
      setPreviews({});
      setReadAt(Date.now());
      const result = await registryBrowseApi.repositories(registryID, cursor, signal);
      if (signal.aborted) return;
      setPage(result);
      void readPreviews(result.items, signal);
    },
    [registryID, cursor, zh],
    { errorText: (err) => registryError(err, zh) },
  );

  return { page, cursor, setCursor, reload, loading, error, readAt, previews, setPreview };
}
