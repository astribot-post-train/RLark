import { useState } from "react";
import { useAbortableRead } from "../components/useAbortableRead";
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
  const { loading, error, reload } = useAbortableRead(
    async (signal) => {
      const result = await registryBrowseApi.tagDetails(registryID, repository, cursor, signal);
      if (signal.aborted) return;
      setRead({ cursor, page: result });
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
  const onlyPage = read !== undefined && !read.cursor && !read.page.next;
  return { cursor, setCursor, openFirstPage, page: read?.page, onlyPage, error, loading, reload };
}
