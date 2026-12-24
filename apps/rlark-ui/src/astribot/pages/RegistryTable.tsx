import { Fragment } from "react";
import { ChevronRight } from "lucide-react";
import { formatChinaDateTime } from "../../utils/time.js";
import { CopyButton } from "../components/CopyButton";
import { bilingual } from "../i18n";
import { pullCommand } from "../lib/registryCommands";
import type { RepositoryRow } from "../lib/registryRows";
import { formatBytes, isRecent, type RegistryVersion } from "../lib/registryVersions";
import { formatRelativeTime } from "../lib/stationDisplay";
import { TagChips } from "./RegistryParts";

function RepositoryLatestCell({
  row: { preview, versions, latest },
  zh,
}: {
  row: RepositoryRow;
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

function UpdatedCell({ latest, now, zh }: { latest?: RegistryVersion; now: number; zh: boolean }) {
  if (!latest?.created) return <span className="muted">—</span>;
  return (
    <span className="registry-when">
      <span>
        {isRecent(latest.created, now) && <i className="registry-fresh" aria-hidden="true" />}
        {formatChinaDateTime(latest.created)}
      </span>
      <small>{formatRelativeTime(latest.created, now, zh)}</small>
    </span>
  );
}

function RepositoryActions({
  row: { name, latest },
  registry,
  zh,
  onOpen,
}: {
  row: RepositoryRow;
  registry: string;
  zh: boolean;
  onOpen: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="row-actions">
      {latest && (
        <CopyButton
          value={pullCommand(`${registry}/${name}:${latest.tags[0]}`)}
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
          onOpen();
        }}
      >
        {t("详情", "Details")}
        <ChevronRight size={14} />
      </button>
    </div>
  );
}

function RepositoryTableRow({
  row,
  registry,
  selected,
  now,
  zh,
  onOpen,
}: {
  row: RepositoryRow;
  registry: string;
  selected: boolean;
  now: number;
  zh: boolean;
  onOpen: () => void;
}) {
  const { latest } = row;
  return (
    <tr
      className={`clickable-row${selected ? " selected" : ""}`}
      tabIndex={0}
      onClick={onOpen}
      onKeyDown={(event) => {
        if (event.key === "Enter" && event.target === event.currentTarget) onOpen();
      }}
    >
      <td>
        <div className="registry-repo">
          <strong>{row.short}</strong>
          {row.namespace && <small>{row.namespace}/</small>}
        </div>
      </td>
      <td>
        <RepositoryLatestCell row={row} zh={zh} />
      </td>
      <td>
        <UpdatedCell latest={latest} now={now} zh={zh} />
      </td>
      <td className="registry-num">{formatBytes(latest?.size)}</td>
      <td className="registry-platform">{latest?.platforms.join(" · ") || "—"}</td>
      <td className="table-actions-col">
        <RepositoryActions row={row} registry={registry} zh={zh} onOpen={onOpen} />
      </td>
    </tr>
  );
}

export function RegistryTable({
  rows,
  registry,
  grouped,
  selected,
  now,
  zh,
  onOpen,
}: {
  rows: RepositoryRow[];
  registry: string;
  // Rows come sorted by name: a heading goes before each namespace's first one.
  grouped: boolean;
  selected: string;
  now: number;
  zh: boolean;
  onOpen: (repository: string) => void;
}) {
  const t = bilingual(zh);
  return (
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
        {rows.map((row, index) => (
          <Fragment key={row.name}>
            {grouped && rows[index - 1]?.namespace !== row.namespace && (
              <tr className="registry-group-row">
                <td colSpan={6}>{row.namespace || t("根目录", "root")}</td>
              </tr>
            )}
            <RepositoryTableRow
              row={row}
              registry={registry}
              selected={selected === row.name}
              now={now}
              zh={zh}
              onOpen={() => onOpen(row.name)}
            />
          </Fragment>
        ))}
      </tbody>
    </table>
  );
}
