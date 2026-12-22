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

function RegistryBrowser({ zh, onSelect }: { zh: boolean; onSelect: (image: string) => void }) {
  const t = bilingual(zh);
  const [registries, setRegistries] = useState<ImageRegistryItem[]>([]);
  const [registryId, setRegistryId] = useState("");
  const [repository, setRepository] = useState("");
  const [cursors, setCursors] = useState<string[]>([""]);
  const [page, setPage] = useState<Page | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const selectedRegistry = registries.find((item) => item.id === registryId);

  // What the open browser shows: the registries, then a registry's repositories or a repository's tags.
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const cursor = cursors[cursors.length - 1];
    setPage(null);
    setLoading(true);
    setError("");
    const read: Promise<() => void> = !registryId
      ? imageRegistriesApi.list(signal).then((items) => () => setRegistries(items))
      : (repository
          ? registryBrowseApi.tags(registryId, repository, cursor, signal)
          : registryBrowseApi.repositories(registryId, cursor, signal)
        ).then((result) => () => setPage(result));
    read
      .then((show) => { if (!signal.aborted) show(); })
      .catch((cause: unknown) => { if (!signal.aborted) setError(registryError(cause, zh)); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [registryId, repository, cursors, zh, retry]);

  const chooseRepository = (name: string) => { setRepository(name); setCursors([""]); setPage(null); };
  const choose = (item: string) => {
    if (!repository) return chooseRepository(item);
    onSelect(`${selectedRegistry!.registry}/${repository}:${item}`);
  };

  return (
    <div className="image-picker-browser">
      <label>
        {t("镜像仓库", "Registry")}
        <select
          value={registryId}
          onChange={(event) => { setRegistryId(event.target.value); setRepository(""); setCursors([""]); setPage(null); setError(""); }}
        >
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
          <button type="button" className="secondary-button" onClick={() => setRetry((count) => count + 1)}>{t("重试", "Retry")}</button>
        </div>
      )}
      {!loading && !error && registries.length === 0 && (
        <p>{t("没有已配置的镜像仓库，请手动输入镜像地址。", "No registries are configured. Enter an image reference manually.")}</p>
      )}
      {selectedRegistry && repository && (
        <button type="button" className="secondary-button" onClick={() => chooseRepository("")}>{t("返回镜像列表", "Back to repositories")}</button>
      )}
      {selectedRegistry && page && !loading && !error && (
        <>
          <div className="image-picker-heading">
            {repository ? `${t("标签", "Tags")}: ${repository}` : t("仓库镜像", "Repository images")}
          </div>
          {page.items.length === 0 && <p>{t("当前页没有内容。", "This page is empty.")}</p>}
          <div className="image-picker-results">
            {page.items.map((item) => (
              <button key={item} type="button" className="image-picker-option" onClick={() => choose(item)}>
                <strong>{item}</strong>
              </button>
            ))}
          </div>
          <div className="image-picker-pagination">
            <button type="button" className="secondary-button" disabled={cursors.length === 1} onClick={() => setCursors((cur) => cur.slice(0, -1))}>
              {t("上一页", "Previous")}
            </button>
            <button type="button" className="secondary-button" disabled={!page.next || cursors.includes(page.next)} onClick={() => setCursors((cur) => [...cur, page.next])}>
              {t("下一页", "Next")}
            </button>
          </div>
        </>
      )}
    </div>
  );
}
