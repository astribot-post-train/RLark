import { useCallback, useEffect, useState } from "react";
import { registryBrowseApi, registryError } from "../registryApi";
import { forEachLimited } from "../lib/forEachLimited";
import type { RepositoryPreview } from "../lib/registryRows";

// One page of a registry's repositories, and the first page of each one's tags as they come in.
export function useRegistryRepositories(registryID: string, zh: boolean) {
  const [page, setPage] = useState<{ items: string[]; next: string } | null>(null);
  const [cursor, setCursor] = useState("");
  const [reads, setReads] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [readAt, setReadAt] = useState(() => Date.now());
  const [previews, setPreviews] = useState<Record<string, RepositoryPreview>>({});

  const setPreview = useCallback((name: string, preview: RepositoryPreview) => {
    setPreviews((current) => ({ ...current, [name]: preview }));
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const readPreview = async (name: string) => {
      const preview = await registryBrowseApi.tagDetails(registryID, name, "", signal).then(
        (tagPage) => ({ page: tagPage }),
        (err: unknown) => ({ error: err }),
      );
      if (!signal.aborted) setPreview(name, preview);
    };
    setLoading(true);
    setError("");
    setPreviews({});
    setReadAt(Date.now());
    registryBrowseApi
      .repositories(registryID, cursor, signal)
      .then((result) => {
        if (signal.aborted) return;
        setPage(result);
        void forEachLimited(result.items, 4, signal, readPreview);
      })
      .catch((err: unknown) => {
        if (!signal.aborted) setError(registryError(err, zh));
      })
      .finally(() => {
        if (!signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [registryID, cursor, reads, zh, setPreview]);

  const reload = () => setReads((count) => count + 1);
  return { page, cursor, setCursor, reload, loading, error, readAt, previews, setPreview };
}
