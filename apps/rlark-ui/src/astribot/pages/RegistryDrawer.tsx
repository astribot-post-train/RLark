import { X } from "lucide-react";
import type { ImageRegistryItem } from "../../backend";
import { formatChinaDateTime } from "../../utils/time.js";
import { StatusPill } from "../components/StatusPill";
import type { RegistryTagDetailPage } from "../registryApi";
import { CopyButton } from "../components/CopyButton";
import { ErrorNotice } from "../components/ErrorNotice";
import { useEscape } from "../components/dialogKeyboard";
import { bilingual } from "../i18n";
import { pullCommand } from "../lib/registryCommands";
import type { RepositoryPreview } from "../lib/registryRows";
import {
  formatBytes,
  groupRegistryVersions,
  newestVersion,
  splitRepository,
  type RegistryVersion,
} from "../lib/registryVersions";
import { formatRelativeTime } from "../lib/stationDisplay";
import { RegistryPager, TagChips } from "./RegistryParts";
import { useRepositoryTags } from "./useRepositoryTags";

function VersionMeta({
  version: { created, size, platforms },
  now,
  zh,
}: {
  version: RegistryVersion;
  now: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  if (!created && size === undefined && platforms.length === 0) return null;
  return (
    <div className="registry-version-meta">
      <span>
        {t("构建", "Built")} <strong>{formatChinaDateTime(created)}</strong>
      </span>
      <span>{formatRelativeTime(created, now, zh)}</span>
      <span>
        {t("大小", "Size")} <strong>{formatBytes(size)}</strong>
      </span>
      <span>{platforms.join(" · ") || "—"}</span>
    </div>
  );
}

function VersionActions({ version, base, zh }: { version: RegistryVersion; base: string; zh: boolean }) {
  const t = bilingual(zh);
  const { digest, tags } = version;
  const reference = `${base}:${tags[0]}`;
  const button = { zh, className: "table-action-button" };
  return (
    <div className="registry-version-actions">
      {digest && (
        <code className="registry-digest" title={digest}>
          {digest.slice(0, 19)}…
        </code>
      )}
      <CopyButton {...button} value={reference} label={t("复制地址", "Copy reference")} />
      <CopyButton {...button} value={pullCommand(reference)} label={t("复制 Pull", "Copy pull")} />
      {digest && (
        <CopyButton
          {...button}
          value={pullCommand(`${base}@${digest}`)}
          label={t("按 digest Pull", "Pull by digest")}
        />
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
  return (
    <article className={`registry-version${isLatest ? " is-latest" : ""}`}>
      <div className="registry-version-top">
        <TagChips tags={version.tags} max={4} />
        {isLatest && <StatusPill tone="status-online">{t("最新", "Latest")}</StatusPill>}
      </div>
      {version.unavailable ? (
        <small className="muted">
          {t(
            "无法读取镜像信息（可能是不支持的格式或仓库重定向）",
            "Image metadata unavailable (unsupported format or registry redirect)",
          )}
        </small>
      ) : (
        <VersionMeta version={version} now={now} zh={zh} />
      )}
      <VersionActions version={version} base={base} zh={zh} />
    </article>
  );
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
  page?: RegistryTagDetailPage;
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
      <div className="registry-section-title">
        <span>{t("版本（按构建时间倒序）", "Versions (newest build first)")}</span>
        <small className="muted">
          {t("同一 digest 的标签合并显示", "Tags with the same digest are merged")}
        </small>
      </div>
      {loading && (
        <p className="muted" role="status">
          {t("加载中…", "Loading…")}
        </p>
      )}
      <ErrorNotice
        message={error}
        className="registry-versions-error"
        retry={{ label: t("重试", "Retry"), onRetry }}
      />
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

function SourceNote({ zh }: { zh: boolean }) {
  return (
    <p className="registry-source-note muted">
      {bilingual(zh)(
        "构建时间、大小和平台由 Gateway 读取镜像 manifest 与 config 得到，并按 digest 缓存。多平台镜像显示全部平台，时间和大小取 linux/amd64。",
        "Build time, size and platforms come from the image manifest and config read by the Gateway and are cached by digest. Multi-platform images list every platform; time and size describe linux/amd64.",
      )}
    </p>
  );
}

type RegistryDrawerProps = {
  item: ImageRegistryItem;
  repository: string;
  initial?: RegistryTagDetailPage;
  zh: boolean;
  now: number;
  onFirstPage: (repository: string, preview: RepositoryPreview) => void;
  onClose: () => void;
};

export function RegistryDrawer({
  item,
  repository,
  initial,
  zh,
  now,
  onFirstPage,
  onClose,
}: RegistryDrawerProps) {
  const { cursor, setCursor, openFirstPage, page, onlyPage, error, loading, reload } = useRepositoryTags({
    registryID: item.id,
    repository,
    initial,
    zh,
    onFirstPage,
  });
  useEscape(onClose, false);

  const versions = page ? groupRegistryVersions(page.items) : [];
  const latest = newestVersion(versions, onlyPage);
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
            nextLabel={bilingual(zh)("下一页标签", "Next tags")}
            zh={zh}
            onFirst={openFirstPage}
            onNext={setCursor}
          />
          <SourceNote zh={zh} />
        </div>
      </aside>
    </>
  );
}
