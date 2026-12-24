import { useCallback, useMemo, useState, type ReactNode } from "react";
import type { ImageRegistryItem } from "../../backend";
import { PageToolbar, RefreshOverlay } from "../../components/shared";
import type { Copy } from "../../i18n";
import { CopyButton } from "../components/CopyButton";
import { ErrorNotice } from "../components/ErrorNotice";
import { bilingual } from "../i18n";
import { registryCommands } from "../lib/registryCommands";
import { namespaceCounts, repositoryRows, type RepositorySort } from "../lib/registryRows";
import { RegistryDrawer } from "./RegistryDrawer";
import { RegistryPager } from "./RegistryParts";
import { RegistryTable } from "./RegistryTable";
import { useRegistryRepositories } from "./useRegistryRepositories";
import "./RegistryBrowser.css";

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

function NamespaceChip({
  label,
  count,
  chosen,
  onChoose,
}: {
  label: string;
  count: number;
  chosen: boolean;
  onChoose: () => void;
}) {
  return (
    <button
      type="button"
      className="registry-namespace-chip"
      aria-pressed={chosen}
      onClick={onChoose}
    >
      {label}
      <em>{count}</em>
    </button>
  );
}

function NamespaceChips({
  namespaces,
  total,
  chosen,
  zh,
  onChoose,
}: {
  namespaces: [namespace: string, count: number][];
  total: number;
  // null is every namespace; "" is the registry's root.
  chosen: string | null;
  zh: boolean;
  onChoose: (namespace: string | null) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="registry-namespaces" role="group" aria-label={t("命名空间", "Namespaces")}>
      <NamespaceChip
        label={t("全部", "All")}
        count={total}
        chosen={chosen === null}
        onChoose={() => onChoose(null)}
      />
      {namespaces.map(([namespace, count]) => (
        <NamespaceChip
          key={namespace}
          label={namespace || t("根目录", "root")}
          count={count}
          chosen={chosen === namespace}
          onChoose={() => onChoose(namespace)}
        />
      ))}
    </div>
  );
}

function RepositoryResults({
  loading,
  error,
  empty,
  zh,
  children,
}: {
  loading: boolean;
  error: string;
  empty: boolean;
  zh: boolean;
  children: ReactNode;
}) {
  const t = bilingual(zh);
  return (
    <div
      className={`table-panel refreshable-region${loading ? " is-refreshing" : ""}`}
      aria-busy={loading}
    >
      <ErrorNotice message={error} spaced />
      {!loading && !error && empty && (
        <p className="table-empty-state">
          {t("当前页没有匹配的镜像", "No matching images on this page")}
        </p>
      )}
      {!error && !empty && children}
      <RefreshOverlay
        visible={loading}
        label={t("正在读取仓库镜像", "Loading registry images")}
      />
    </div>
  );
}

// The search, namespace and order of a page of repositories, and the rows they leave.
function useRepositoryFilter({ page, previews }: ReturnType<typeof useRegistryRepositories>) {
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<RepositorySort>("time");
  const [namespace, setNamespace] = useState<string | null>(null);
  const names = useMemo(() => page?.items ?? [], [page]);
  const namespaces = useMemo(() => namespaceCounts(names), [names]);
  const rows = useMemo(
    () => repositoryRows(names, previews, { query, namespace, sort }),
    [names, previews, query, namespace, sort],
  );
  return { query, setQuery, sort, setSort, namespace, setNamespace, namespaces, total: names.length, rows };
}

function RepositoryHeading({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="registry-browser-heading">
      <h3>{t("仓库镜像", "Registry images")}</h3>
      <p className="muted">
        {t(
          "实时读取仓库，每页最多 50 个镜像；搜索和筛选仅针对当前页。",
          "Read live from the registry, up to 50 repositories per page; search and filters apply to the current page.",
        )}
      </p>
    </div>
  );
}

function RepositoryToolbar({
  filter: { query, setQuery, sort, setSort, rows },
  loading,
  zh,
  copy,
  onRefresh,
}: {
  filter: ReturnType<typeof useRepositoryFilter>;
  loading: boolean;
  zh: boolean;
  copy: Copy;
  onRefresh: () => void;
}) {
  const t = bilingual(zh);
  return (
    <PageToolbar
      placeholder={t("搜索镜像或标签...", "Search images or tags...")}
      value={query}
      onChange={setQuery}
      count={rows.length}
      copy={copy}
      refreshing={loading}
      onRefresh={onRefresh}
      filterValue={sort}
      onFilterChange={(value) => setSort(value as RepositorySort)}
      filterOptions={[
        { value: "time", label: t("最近更新优先", "Recently updated") },
        { value: "name", label: t("按名称", "By name") },
      ]}
    />
  );
}

type RepositoryPanelProps = {
  item: ImageRegistryItem;
  repositories: ReturnType<typeof useRegistryRepositories>;
  selected: string;
  zh: boolean;
  copy: Copy;
  // Opens a repository's drawer; "" closes it.
  onSelect: (repository: string) => void;
};

// One page of the registry's repositories, searched, filtered and sorted.
function RepositoryPanel({ item, repositories, selected, zh, copy, onSelect }: RepositoryPanelProps) {
  const { page, cursor, setCursor, reload, loading, error, readAt } = repositories;
  const filter = useRepositoryFilter(repositories);
  const { sort, namespace, setNamespace, namespaces, rows } = filter;

  const openPage = (next: string) => {
    setCursor(next);
    setNamespace(null);
    onSelect("");
  };

  return (
    <section className="node-detail-section storage-detail-panel registry-browser-panel">
      <RepositoryHeading zh={zh} />
      <RepositoryToolbar
        filter={filter}
        loading={loading}
        zh={zh}
        copy={copy}
        onRefresh={() => {
          onSelect("");
          reload();
        }}
      />
      {namespaces.length > 1 && (
        <NamespaceChips
          namespaces={namespaces}
          total={filter.total}
          chosen={namespace}
          zh={zh}
          onChoose={setNamespace}
        />
      )}
      <RepositoryResults loading={loading} error={error} empty={rows.length === 0} zh={zh}>
        <RegistryTable
          rows={rows}
          registry={item.registry}
          grouped={sort === "name" && namespaces.length > 1}
          selected={selected}
          now={readAt}
          zh={zh}
          onOpen={onSelect}
        />
      </RepositoryResults>
      <RegistryPager
        cursor={cursor}
        next={error ? undefined : page?.next}
        loading={loading}
        nextLabel={bilingual(zh)("下一页", "Next page")}
        zh={zh}
        onFirst={() => openPage("")}
        onNext={openPage}
      />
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
  const [repository, setRepository] = useState("");
  const closeDrawer = useCallback(() => setRepository(""), []);
  const repositories = useRegistryRepositories(item.id, zh);
  const { readAt, previews, setPreview } = repositories;
  const openPreview = previews[repository];

  return (
    <>
      <RepositoryPanel
        item={item}
        repositories={repositories}
        selected={repository}
        zh={zh}
        copy={copy}
        onSelect={setRepository}
      />
      <RegistryPushPullGuide commands={registryCommands(item.registry, item.username)} zh={zh} />
      {repository && (
        <RegistryDrawer
          key={repository}
          item={item}
          repository={repository}
          initial={openPreview && "page" in openPreview ? openPreview.page : undefined}
          zh={zh}
          now={readAt}
          onFirstPage={setPreview}
          onClose={closeDrawer}
        />
      )}
    </>
  );
}
