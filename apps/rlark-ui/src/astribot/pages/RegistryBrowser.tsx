import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { ChevronRight } from "lucide-react";
import type { ImageRegistryItem } from "../../backend";
import { PageToolbar, RefreshOverlay } from "../../components/shared";
import type { Copy } from "../../i18n";
import { formatChinaDateTime } from "../../utils/time.js";
import { registryBrowseApi, registryError } from "../registryApi";
import { CopyButton } from "../components/CopyButton";
import { bilingual } from "../i18n";
import { forEachLimited } from "../lib/forEachLimited";
import { pullCommand, registryCommands } from "../lib/registryCommands";
import {
  formatBytes,
  groupRegistryVersions,
  isRecent,
  splitRepository,
  type RegistryVersion,
} from "../lib/registryVersions";
import { formatRelativeTime } from "../lib/stationDisplay";
import {
  RegistryDrawer,
  RegistryPager,
  TagChips,
  type DetailPreview,
} from "./RegistryDrawer";
import "./RegistryBrowser.css";

type Page = { items: string[]; next: string };
type SortMode = "time" | "name";

function RepositoryLatestCell({
  preview,
  versions,
  latest,
  zh,
}: {
  preview?: DetailPreview;
  versions?: RegistryVersion[];
  latest?: RegistryVersion;
  zh: boolean;
}) {
  const t = bilingual(zh);
  if (!preview) {
    return (
      <span className="muted" role="status">
        {t("正在加载标签…", "Loading tags…")}
      </span>
    );
  }
  if ("error" in preview) {
    return (
      <span className="registry-tag-preview-error" role="status">
        {t("标签加载失败，请刷新重试", "Failed to load tags; refresh to retry")}
      </span>
    );
  }
  if (!versions?.length) {
    return <span className="muted">{t("没有标签", "No tags")}</span>;
  }
  if (preview.page.next) {
    return (
      <span className="muted">
        {t("标签超过一页，请在详情中查看", "More than one page of tags; see details")}
      </span>
    );
  }
  if (!latest) {
    return <span className="muted">{t("无法读取镜像信息", "Metadata unavailable")}</span>;
  }
  const otherVersions = versions.length - 1;
  return (
    <span className="registry-latest">
      <TagChips tags={latest.tags} max={1} />
      {otherVersions > 0 && (
        <span className="muted registry-more">
          {t(`另 ${otherVersions} 个版本`, `+${otherVersions} versions`)}
        </span>
      )}
    </span>
  );
}

function RegistryPushPullGuide({ commands, zh }: { commands: string[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <section className="node-detail-section storage-detail-panel registry-browser-panel">
      <h3>{t("Push / Pull 操作指南", "Push / pull guide")}</h3>
      <p>
        {t(
          "客户端需先具备网络访问并信任仓库 CA。密码在登录提示中输入，不会显示在命令中。请替换示例镜像名称及标签。",
          "The client must reach the registry and trust its CA. Enter the password at the login prompt; it is not included in the commands. Replace the example image and tag.",
        )}
      </p>
      {commands.map((command) => (
        <div className="registry-command" key={command}>
          <code>{command}</code>{" "}
          <CopyButton value={command} label={t("复制", "Copy")} zh={zh} />
        </div>
      ))}
      <p className="muted">
        {t(
          "上传和下载由 Docker 客户端执行；不要关闭 TLS 校验。",
          "Push and pull run in the Docker client; do not disable TLS verification.",
        )}
      </p>
    </section>
  );
}

export function RegistryBrowser({
  item,
  zh,
  copy,
}: {
  item: ImageRegistryItem;
  zh: boolean;
  copy: Copy;
}) {
  const t = bilingual(zh);
  const [page, setPage] = useState<Page | null>(null);
  const [cursor, setCursor] = useState("");
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<SortMode>("time");
  const [namespace, setNamespace] = useState<string | null>(null);
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [repository, setRepository] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const [previews, setPreviews] = useState<Record<string, DetailPreview>>({});

  const setPreview = useCallback((name: string, preview: DetailPreview) => {
    setPreviews((current) => ({ ...current, [name]: preview }));
  }, []);
  const closeDrawer = useCallback(() => setRepository(""), []);
  const commands = registryCommands(item.registry, item.username);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    setPreviews({});
    setNow(Date.now());
    registryBrowseApi
      .repositories(item.id, cursor, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) {
          setPage(result);
          // The first page of each repository's tags, four at a time.
          void forEachLimited(result.items, 4, controller.signal, async (name) => {
            const preview = await registryBrowseApi
              .tagDetails(item.id, name, "", controller.signal)
              .then(
                (tagPage) => ({ page: tagPage }),
                (err: unknown) => ({ error: err }),
              );
            if (!controller.signal.aborted) setPreview(name, preview);
          });
        }
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(registryError(err, zh));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [item.id, cursor, refresh, zh, setPreview]);

  const rows = useMemo(() => {
    const term = query.trim().toLowerCase();
    return (page?.items ?? [])
      .map((name) => {
        const preview = previews[name];
        const versions =
          preview && "page" in preview ? groupRegistryVersions(preview.page.items) : undefined;
        // The registry pages tags by name, so the first of several pages need not hold the newest one.
        const complete = preview && "page" in preview && !preview.page.next;
        return {
          name,
          ...splitRepository(name),
          preview,
          versions,
          latest: complete ? versions?.find((version) => !version.unavailable) : undefined,
        };
      })
      .filter(
        (row) =>
          (namespace === null || row.namespace === namespace) &&
          (!term ||
            row.name.toLowerCase().includes(term) ||
            (row.versions?.some((version) =>
              version.tags.some((tag) => tag.toLowerCase().includes(term)),
            ) ??
              false)),
      )
      .sort((a, b) => {
        if (sort === "name") return a.name.localeCompare(b.name);
        const at = a.latest?.created ? Date.parse(a.latest.created) : -Infinity;
        const bt = b.latest?.created ? Date.parse(b.latest.created) : -Infinity;
        return bt - at || a.name.localeCompare(b.name);
      });
  }, [page, previews, query, namespace, sort]);

  const namespaces = useMemo(() => {
    const counts = new Map<string, number>();
    for (const name of page?.items ?? []) {
      const key = splitRepository(name).namespace;
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    return [...counts.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [page]);
  const namespaceLabel = (value: string) => value || t("根目录", "root");
  const selectedPreview = repository ? previews[repository] : undefined;

  return (
    <>
      <section className="node-detail-section storage-detail-panel registry-browser-panel">
        <div className="registry-browser-heading">
          <div>
            <h3>{t("仓库镜像", "Registry images")}</h3>
            <p className="muted">
              {t(
                "实时读取仓库，每页最多 50 个镜像；搜索和筛选仅针对当前页。",
                "Read live from the registry, up to 50 repositories per page; search and filters apply to the current page.",
              )}
            </p>
          </div>
        </div>
        <PageToolbar
          placeholder={t("搜索镜像或标签...", "Search images or tags...")}
          value={query}
          onChange={setQuery}
          count={rows.length}
          copy={copy}
          refreshing={loading}
          onRefresh={() => {
            setRepository("");
            setRefresh(refresh + 1);
          }}
          filterValue={sort}
          onFilterChange={(value) => setSort(value as SortMode)}
          filterOptions={[
            { value: "time", label: t("最近更新优先", "Recently updated") },
            { value: "name", label: t("按名称", "By name") },
          ]}
        />
        {namespaces.length > 1 && (
          <div className="registry-namespaces" role="group" aria-label={t("命名空间", "Namespaces")}>
            {[["", page?.items.length ?? 0] as [string, number], ...namespaces].map(
              ([value, count], index) => (
                <button
                  key={index === 0 ? "*all" : value || "*root"}
                  type="button"
                  className="registry-namespace-chip"
                  aria-pressed={index === 0 ? namespace === null : namespace === value}
                  onClick={() => setNamespace(index === 0 ? null : value)}
                >
                  {index === 0 ? t("全部", "All") : namespaceLabel(value)}
                  <em>{count}</em>
                </button>
              ),
            )}
          </div>
        )}
        <div
          className={`table-panel refreshable-region${loading ? " is-refreshing" : ""}`}
          aria-busy={loading}
        >
          {error && (
            <p className="cert-error" role="alert">
              {error}
            </p>
          )}
          {!loading && !error && rows.length === 0 && (
            <p className="table-empty-state">
              {t("当前页没有匹配的镜像", "No matching images on this page")}
            </p>
          )}
          {!error && rows.length > 0 && (
            <table className="registry-table">
              <thead>
                <tr>
                  <th>{t("镜像", "Repository")}</th>
                  <th>{t("最新版本", "Latest version")}</th>
                  <th>{t("更新时间", "Updated")}</th>
                  <th className="registry-num">{t("大小", "Size")}</th>
                  <th>{t("平台", "Platform")}</th>
                  <th className="table-actions-col">{t("操作", "Actions")}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row, index) => {
                  const groupStart =
                    sort === "name" &&
                    (index === 0 || rows[index - 1].namespace !== row.namespace);
                  const reference = row.latest
                    ? `${item.registry}/${row.name}:${row.latest.tags[0]}`
                    : "";
                  return (
                    <Fragment key={row.name}>
                      {groupStart && namespaces.length > 1 && (
                        <tr className="registry-group-row">
                          <td colSpan={6}>{namespaceLabel(row.namespace)}</td>
                        </tr>
                      )}
                      <tr
                        className={`clickable-row${repository === row.name ? " selected" : ""}`}
                        tabIndex={0}
                        onClick={() => setRepository(row.name)}
                        onKeyDown={(event) => {
                          if (event.key === "Enter" && event.target === event.currentTarget)
                            setRepository(row.name);
                        }}
                      >
                        <td>
                          <div className="registry-repo">
                            <strong>{row.short}</strong>
                            {row.namespace && <small>{row.namespace}/</small>}
                          </div>
                        </td>
                        <td>
                          <RepositoryLatestCell
                            preview={row.preview}
                            versions={row.versions}
                            latest={row.latest}
                            zh={zh}
                          />
                        </td>
                        <td>
                          {row.latest?.created ? (
                            <span className="registry-when">
                              <span>
                                {isRecent(row.latest.created, now) && (
                                  <i className="registry-fresh" aria-hidden="true" />
                                )}
                                {formatChinaDateTime(row.latest.created)}
                              </span>
                              <small>{formatRelativeTime(row.latest.created, now, zh)}</small>
                            </span>
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </td>
                        <td className="registry-num">{formatBytes(row.latest?.size)}</td>
                        <td className="registry-platform">
                          {row.latest?.platforms.join(" · ") || "—"}
                        </td>
                        <td className="table-actions-col">
                          <div className="row-actions">
                            {reference && (
                              <CopyButton
                                value={pullCommand(reference)}
                                label={t("复制 Pull", "Copy pull")}
                                zh={zh}
                                className="table-action-button"
                              />
                            )}
                            <button
                              className="table-action-button"
                              type="button"
                              aria-haspopup="dialog"
                              onClick={(event) => {
                                event.stopPropagation();
                                setRepository(row.name);
                              }}
                            >
                              {t("详情", "Details")}
                              <ChevronRight size={14} />
                            </button>
                          </div>
                        </td>
                      </tr>
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          )}
          <RefreshOverlay
            visible={loading}
            label={t("正在读取仓库镜像", "Loading registry images")}
          />
        </div>
        <RegistryPager
          cursor={cursor}
          next={error ? undefined : page?.next}
          loading={loading}
          firstLabel={t("第一页", "First page")}
          nextLabel={t("下一页", "Next page")}
          onFirst={() => {
            setCursor("");
            setNamespace(null);
            setRepository("");
          }}
          onNext={() => {
            setCursor(page!.next);
            setNamespace(null);
            setRepository("");
          }}
        />
      </section>
      <RegistryPushPullGuide commands={commands} zh={zh} />
      {repository && (
        <RegistryDrawer
          key={repository}
          item={item}
          repository={repository}
          initial={
            selectedPreview && "page" in selectedPreview ? selectedPreview.page : undefined
          }
          zh={zh}
          now={now}
          onFirstPage={setPreview}
          onClose={closeDrawer}
        />
      )}
    </>
  );
}
