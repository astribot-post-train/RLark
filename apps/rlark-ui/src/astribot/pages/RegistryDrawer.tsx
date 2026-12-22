import { useEffect, useState } from "react";
import { X } from "lucide-react";
import type { ImageRegistryItem } from "../../backend";
import { formatChinaDateTime } from "../../utils/time.js";
import { registryBrowseApi, registryError, type RegistryTagDetailPage } from "../api";
import { CopyButton } from "../components/CopyButton";
import { useEscape } from "../components/dialogKeyboard";
import { bilingual } from "../i18n";
import { pullCommand } from "../lib/registryCommands";
import type { RepositoryPreview } from "../lib/registryRows";
import {
  formatBytes,
  groupRegistryVersions,
  splitRepository,
  type RegistryVersion,
} from "../lib/registryVersions";
import { formatRelativeTime } from "../lib/stationDisplay";

export function TagChips({ tags, max }: { tags: string[]; max: number }) {
  const [main, ...aliases] = tags;
  return (
    <span className="registry-tag-previews">
      <code className="registry-tag-chip" title={main}>
        {main}
      </code>
      {aliases.slice(0, max).map((alias) => (
        <code className="registry-tag-chip is-alias" key={alias} title={alias}>
          {alias}
        </code>
      ))}
      {aliases.length > max && (
        <span className="muted registry-more">+{aliases.length - max}</span>
      )}
    </span>
  );
}

export function RegistryPager({
  cursor,
  next,
  loading,
  nextLabel,
  zh,
  onFirst,
  onNext,
}: {
  cursor: string;
  next?: string;
  loading: boolean;
  nextLabel: string;
  zh: boolean;
  onFirst: () => void;
  onNext: (cursor: string) => void;
}) {
  if (!cursor && !next) return null;
  return (
    <div className="registry-pager">
      {cursor && (
        <button className="secondary-button" type="button" onClick={onFirst}>
          {bilingual(zh)("第一页", "First page")}
        </button>
      )}
      {next && (
        <button
          className="secondary-button"
          type="button"
          disabled={loading}
          onClick={() => onNext(next)}
        >
          {nextLabel}
        </button>
      )}
    </div>
  );
}

function RegistryVersionCard({
  version,
  base,
  isLatest,
  now,
  zh,
}: {
  version: RegistryVersion;
  base: string;
  isLatest: boolean;
  now: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const reference = `${base}:${version.tags[0]}`;
  const hasMeta =
    Boolean(version.created) || version.size !== undefined || version.platforms.length > 0;
  return (
    <article className={`registry-version${isLatest ? " is-latest" : ""}`}>
      <div className="registry-version-top">
        <TagChips tags={version.tags} max={4} />
        {isLatest && (
          <span className="status status-online">
            <i />
            {t("最新", "Latest")}
          </span>
        )}
      </div>
      {version.unavailable ? (
        <small className="muted">
          {t(
            "无法读取镜像信息（可能是不支持的格式或仓库重定向）",
            "Image metadata unavailable (unsupported format or registry redirect)",
          )}
        </small>
      ) : hasMeta ? (
        <div className="registry-version-meta">
          <span>
            {t("构建", "Built")} <strong>{formatChinaDateTime(version.created)}</strong>
          </span>
          <span>{formatRelativeTime(version.created, now, zh)}</span>
          <span>
            {t("大小", "Size")} <strong>{formatBytes(version.size)}</strong>
          </span>
          <span>{version.platforms.join(" · ") || "—"}</span>
        </div>
      ) : null}
      <div className="registry-version-actions">
        {version.digest && (
          <code className="registry-digest" title={version.digest}>
            {version.digest.slice(0, 19)}…
          </code>
        )}
        <CopyButton
          value={reference}
          label={t("复制地址", "Copy reference")}
          zh={zh}
          className="table-action-button"
        />
        <CopyButton
          value={pullCommand(reference)}
          label={t("复制 Pull", "Copy pull")}
          zh={zh}
          className="table-action-button"
        />
        {version.digest && (
          <CopyButton
            value={pullCommand(`${base}@${version.digest}`)}
            label={t("按 digest Pull", "Pull by digest")}
            zh={zh}
            className="table-action-button"
          />
        )}
      </div>
    </article>
  );
}

// The open page of a repository's tags. initial, the first page the list already read, saves the first request.
function useRepositoryTags({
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
        setPage(result);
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
  return { cursor, setCursor, page, error, loading, reload };
}

function RepositoryHeader({
  repository,
  reference,
  zh,
  onClose,
}: {
  repository: string;
  reference: string;
  zh: boolean;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  const { namespace } = splitRepository(repository);
  const closeLabel = t("关闭", "Close");
  return (
    <div className="addon-drawer-header registry-drawer-header">
      <div>
        {namespace && <span className="eyebrow">{namespace}</span>}
        <h3 id="registry-drawer-title">{repository}</h3>
        <div className="registry-drawer-ref">
          <code>{reference}</code>
          <CopyButton
            value={reference}
            label={t("复制仓库地址", "Copy repository")}
            zh={zh}
            iconOnly
          />
        </div>
      </div>
      <button
        type="button"
        className="icon-button"
        onClick={onClose}
        aria-label={closeLabel}
        title={closeLabel}
      >
        <X size={16} />
      </button>
    </div>
  );
}

function RepositoryFacts({
  page,
  versions,
  latest,
  now,
  zh,
}: {
  page: RegistryTagDetailPage | null;
  versions: RegistryVersion[];
  latest?: RegistryVersion;
  now: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const tagCountNote = page
    ? t(
        `${page.items.length} 个标签${page.next ? "（当前页）" : ""}`,
        `${page.items.length} tags${page.next ? " (this page)" : ""}`,
      )
    : "";

  return (
    <div className="registry-facts">
      <div>
        <span>{t("版本数", "Versions")}</span>
        <strong>{page ? versions.length : "—"}</strong>
        <small className="muted">{tagCountNote}</small>
      </div>
      <div>
        <span>{t("最近构建", "Latest build")}</span>
        <strong>{formatChinaDateTime(latest?.created)}</strong>
        <small className="muted">{formatRelativeTime(latest?.created, now, zh)}</small>
      </div>
      <div>
        <span>{t("最新大小", "Latest size")}</span>
        <strong>{formatBytes(latest?.size)}</strong>
        <small className="muted">{t("config + 压缩层", "config + compressed layers")}</small>
      </div>
    </div>
  );
}

function VersionList({
  versions,
  latest,
  base,
  loading,
  error,
  now,
  zh,
  onRetry,
}: {
  versions: RegistryVersion[];
  latest?: RegistryVersion;
  base: string;
  loading: boolean;
  error: string;
  now: number;
  zh: boolean;
  onRetry: () => void;
}) {
  const t = bilingual(zh);
  return (
    <>
      {loading && (
        <p className="muted" role="status">
          {t("加载中…", "Loading…")}
        </p>
      )}
      {error && (
        <div className="cert-error" role="alert">
          <p>{error}</p>
          <button type="button" className="secondary-button" onClick={onRetry}>
            {t("重试", "Retry")}
          </button>
        </div>
      )}
      {!loading && !error && versions.length === 0 && (
        <p className="muted">{t("没有标签", "No tags")}</p>
      )}
      {!error &&
        versions.map((version) => (
          <RegistryVersionCard
            key={version.key}
            version={version}
            base={base}
            isLatest={version === latest}
            now={now}
            zh={zh}
          />
        ))}
    </>
  );
}

export function RegistryDrawer({
  item,
  repository,
  initial,
  zh,
  now,
  onFirstPage,
  onClose,
}: {
  item: ImageRegistryItem;
  repository: string;
  initial?: RegistryTagDetailPage;
  zh: boolean;
  now: number;
  onFirstPage: (repository: string, preview: RepositoryPreview) => void;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  const { cursor, setCursor, page, error, loading, reload } = useRepositoryTags({
    registryID: item.id,
    repository,
    initial,
    zh,
    onFirstPage,
  });
  useEscape(onClose, false);

  const versions = page ? groupRegistryVersions(page.items) : [];
  // The registry pages tags by name: no single page of several tells which version is the newest.
  const latest =
    cursor || page?.next ? undefined : versions.find((version) => !version.unavailable);
  const base = `${item.registry}/${repository}`;

  return (
    <>
      <div className="addon-drawer-overlay" onClick={onClose} />
      <aside
        className="addon-drawer registry-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby="registry-drawer-title"
      >
        <RepositoryHeader repository={repository} reference={base} zh={zh} onClose={onClose} />
        <div className="addon-drawer-body registry-drawer-body">
          <RepositoryFacts page={page} versions={versions} latest={latest} now={now} zh={zh} />

          <div className="registry-section-title">
            <span>{t("版本（按构建时间倒序）", "Versions (newest build first)")}</span>
            <small className="muted">
              {t("同一 digest 的标签合并显示", "Tags with the same digest are merged")}
            </small>
          </div>
          <VersionList
            versions={versions}
            latest={latest}
            base={base}
            loading={loading}
            error={error}
            now={now}
            zh={zh}
            onRetry={reload}
          />
          <RegistryPager
            cursor={cursor}
            next={error ? undefined : page?.next}
            loading={loading}
            nextLabel={t("下一页标签", "Next tags")}
            zh={zh}
            onFirst={() => {
              setCursor("");
              reload();
            }}
            onNext={setCursor}
          />
          <p className="registry-source-note muted">
            {t(
              "构建时间、大小和平台由 Gateway 读取镜像 manifest 与 config 得到，并按 digest 缓存。多平台镜像显示全部平台，时间和大小取 linux/amd64。",
              "Build time, size and platforms come from the image manifest and config read by the Gateway and are cached by digest. Multi-platform images list every platform; time and size describe linux/amd64.",
            )}
          </p>
        </div>
      </aside>
    </>
  );
}
