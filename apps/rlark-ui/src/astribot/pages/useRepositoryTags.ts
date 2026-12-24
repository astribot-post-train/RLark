import { useState } from "react";
import { useAbortableRead } from "../components/useAbortableRead";
import { registryBrowseApi, registryError, type RegistryTagDetailPage } from "../registryApi";
import type { RepositoryPreview } from "../lib/registryRows";

// The open page of a repository's tags. initial, the first page the list already read, saves the first request.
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
  const [page, setPage] = useState<RegistryTagDetailPage | null>(initial ?? null);
  const { loading, error, reload } = useAbortableRead(
    async (signal) => {
      const result = await registryBrowseApi.tagDetails(registryID, repository, cursor, signal);
      if (signal.aborted) return;
      setPage(result);
      if (!cursor) onFirstPage(repository, { page: result });
    },
    [registryID, repository, cursor, zh, onFirstPage],
    // initial only seeds the first page: a later preview of the list does not read again.
    { errorText: (err) => registryError(err, zh), enabled: Boolean(cursor) || !initial },
  );

  // Read anew even when initial has it: the page shown is a later one.
  const openFirstPage = () => {
    setCursor("");
    reload();
  };
  return { cursor, setCursor, openFirstPage, page, error, loading, reload };
}
