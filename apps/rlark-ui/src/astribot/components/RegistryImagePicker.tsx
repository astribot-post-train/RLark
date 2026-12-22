import { useEffect, useState, type ReactElement } from "react";
import { imageRegistriesApi, type ImageRegistryItem } from "../../backend";
import { registryBrowseApi, registryError } from "../registryApi";
import { formatRelativeTime } from "../lib/stationDisplay";
import { bilingual } from "../i18n";
import "./RegistryImagePicker.css";

type ImageUsage = { image: string; useCount: number; lastUsedAt: string };
type Page = { items: string[]; next: string };

export function RegistryImagePicker({ zh, value, onChange, recentImages, errorId }: {
  zh: boolean;
  value: string;
  onChange: (image: string) => void;
  recentImages: ImageUsage[];
  /** The element that says why the value is refused, while it is. */
  errorId?: string;
}): ReactElement {
  const t = bilingual(zh);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [browserOpen, setBrowserOpen] = useState(false);
  const filteredRecent = recentImages.filter((item) => item.image.toLowerCase().includes(value.trim().toLowerCase()));

  return (
    <div className="image-picker">
      <div
        className="image-picker-input"
        onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setHistoryOpen(false); }}
      >
        <input
          className={errorId && "input-invalid"}
          aria-invalid={Boolean(errorId)}
          aria-describedby={errorId}
          value={value}
          onFocus={() => setHistoryOpen(true)}
          onChange={(event) => { onChange(event.target.value); setHistoryOpen(true); }}
          placeholder={t("例如：docker.io/library/ubuntu:22.04（需确保集群可访问）", "Example: docker.io/library/ubuntu:22.04 (must be cluster-accessible)")}
        />
        {historyOpen && filteredRecent.length > 0 && (
          <div className="image-picker-list">
            <div className="image-picker-heading">
              {t("最近使用（可能已失效，请确认地址）", "Recently used (may be stale; verify the reference)")}
            </div>
            {filteredRecent.map((item) => {
              const when = formatRelativeTime(item.lastUsedAt, Date.now(), zh);
              return (
                <button
                  key={item.image} type="button" className="image-picker-option"
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => { onChange(item.image); setHistoryOpen(false); }}
                >
                  <strong>{item.image}</strong>
                  <small>{t(`${when}使用 · ${item.useCount} 次`, `${when} · used ${item.useCount} times`)}</small>
                </button>
              );
            })}
          </div>
        )}
      </div>
      <button
        type="button" className="secondary-button image-picker-browse" aria-expanded={browserOpen}
        onClick={() => setBrowserOpen((open) => !open)}
      >
        {browserOpen ? t("关闭仓库浏览", "Close registry browser") : t("浏览已配置镜像仓库", "Browse configured registries")}
      </button>
      {browserOpen && (
        <RegistryBrowser zh={zh} onSelect={(image) => { onChange(image); setBrowserOpen(false); }} />
      )}
    </div>
  );
}

// What the open browser shows: the registries, then a registry's repositories or a repository's tags, a page at a time.
function useRegistryPages(zh: boolean) {
  const [registries, setRegistries] = useState<ImageRegistryItem[]>([]);
  const [place, setPlace] = useState({ registryId: "", repository: "", cursors: [""] });
  const [page, setPage] = useState<Page | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [retries, setRetries] = useState(0);
  const { registryId, repository, cursors } = place;

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const cursor = cursors[cursors.length - 1];
    const read = async () => {
      if (!registryId) {
        const items = await imageRegistriesApi.list(signal);
        if (!signal.aborted) setRegistries(items);
        return;
      }
      const next = repository
        ? await registryBrowseApi.tags(registryId, repository, cursor, signal)
        : await registryBrowseApi.repositories(registryId, cursor, signal);
      if (!signal.aborted) setPage(next);
    };
    setPage(null);
    setLoading(true);
    setError("");
    read()
      .catch((cause: unknown) => { if (!signal.aborted) setError(registryError(cause, zh)); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [registryId, repository, cursors, zh, retries]);

  // A new place shows nothing of the one before it, not even for the draw that comes ahead of its read.
  const go = (next: Partial<typeof place>) => {
    setPlace({ ...place, ...next });
    setPage(null);
    setError("");
  };
  return { registries, ...place, page, loading, error, go, retry: () => setRetries((count) => count + 1) };
}

function RegistryBrowser({ zh, onSelect }: { zh: boolean; onSelect: (image: string) => void }) {
  const t = bilingual(zh);
  const { registries, registryId, repository, cursors, page, loading, error, go, retry } = useRegistryPages(zh);
  const selectedRegistry = registries.find((item) => item.id === registryId);
  const openRepository = (name: string) => go({ repository: name, cursors: [""] });
  const choose = (item: string) =>
    repository ? onSelect(`${selectedRegistry!.registry}/${repository}:${item}`) : openRepository(item);

  return (
    <div className="image-picker-browser">
      <label>
        {t("镜像仓库", "Registry")}
        <select value={registryId} onChange={(event) => go({ registryId: event.target.value, repository: "", cursors: [""] })}>
          <option value="">{t("请选择仓库", "Select a registry")}</option>
          {registries.map((item) => (
            <option key={item.id} value={item.id}>{item.name} · {item.registry}</option>
          ))}
        </select>
      </label>
      {loading && <p role="status">{t("加载中…", "Loading…")}</p>}
      {error && (
        <div role="alert">
          <p>{error}</p>
          <button type="button" className="secondary-button" onClick={retry}>{t("重试", "Retry")}</button>
        </div>
      )}
      {!loading && !error && registries.length === 0 && (
        <p>{t("没有已配置的镜像仓库，请手动输入镜像地址。", "No registries are configured. Enter an image reference manually.")}</p>
      )}
      {selectedRegistry && repository && (
        <button type="button" className="secondary-button" onClick={() => openRepository("")}>{t("返回镜像列表", "Back to repositories")}</button>
      )}
      {selectedRegistry && page && !loading && !error && (
        <RegistryPage
          page={page} heading={repository ? `${t("标签", "Tags")}: ${repository}` : t("仓库镜像", "Repository images")}
          cursors={cursors} onCursors={(next) => go({ cursors: next })} onChoose={choose} zh={zh}
        />
      )}
    </div>
  );
}

// cursors are those of the pages from the first to this one.
function RegistryPage({ page, heading, cursors, onCursors, onChoose, zh }: {
  page: Page; heading: string; cursors: string[]; onCursors: (cursors: string[]) => void; onChoose: (item: string) => void; zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <>
      <div className="image-picker-heading">{heading}</div>
      {page.items.length === 0 && <p>{t("当前页没有内容。", "This page is empty.")}</p>}
      <div className="image-picker-results">
        {page.items.map((item) => (
          <button key={item} type="button" className="image-picker-option" onClick={() => onChoose(item)}>
            <strong>{item}</strong>
          </button>
        ))}
      </div>
      <div className="image-picker-pagination">
        <button type="button" className="secondary-button" disabled={cursors.length === 1} onClick={() => onCursors(cursors.slice(0, -1))}>
          {t("上一页", "Previous")}
        </button>
        <button type="button" className="secondary-button" disabled={!page.next || cursors.includes(page.next)} onClick={() => onCursors([...cursors, page.next])}>
          {t("下一页", "Next")}
        </button>
      </div>
    </>
  );
}
