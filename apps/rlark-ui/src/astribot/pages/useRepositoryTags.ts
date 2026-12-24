import { useEffect, useState } from "react";
import { registryBrowseApi, registryError, type RegistryTagDetailPage } from "../registryApi";
import type { RepositoryPreview } from "../lib/registryRows";

// The open page of a repository's tags. initial, the first page the list already read, saves the first request. A page
// stays until the next one arrives, so whether it is the only one follows from the cursor it was read with.
export function useRepositoryTags({
  registryID,
  repository,
  initial,
  zh,
  onFirstPage,
}: {
  registryID: string;
  repository: string;
  initial?: RegistryTagDetailPage;
  zh: boolean;
  onFirstPage: (repository: string, preview: RepositoryPreview) => void;
}) {
  const [cursor, setCursor] = useState("");
  const [read, setRead] = useState(initial && { cursor: "", page: initial });
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(!initial);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    if (!cursor && initial && retry === 0) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    registryBrowseApi
      .tagDetails(registryID, repository, cursor, controller.signal)
      .then((result) => {
        if (controller.signal.aborted) return;
        setRead({ cursor, page: result });
        if (!cursor) onFirstPage(repository, { page: result });
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(registryError(err, zh));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
    // `initial` only seeds the first page; later preview updates must not refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [registryID, repository, cursor, retry, zh, onFirstPage]);

  const reload = () => setRetry((value) => value + 1);
  const onlyPage = read !== undefined && !read.cursor && !read.page.next;
  return { cursor, setCursor, page: read?.page, onlyPage, error, loading, reload };
}
