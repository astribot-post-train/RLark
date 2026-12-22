import { useEffect, useState, type MouseEvent } from "react";
import { Boxes, Database, FolderOpen, HardDrive, Pencil, Plus, Trash2 } from "lucide-react";
import { storageClassesApi } from "../../backend";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import {
  ColumnFilterButton,
  PageToolbar,
  Pagination,
  RefreshOverlay,
  useColumnFilter,
} from "../../components/shared";
import { copy, type Copy } from "../../i18n";
import { confirmInPage } from "../components/ConfirmDialog";
import { storageCopy } from "../i18n";
import { storageLocation, storageProviderLabel } from "../lib/smbStorage";
import { normalizeStorageClass, type StorageClass } from "../lib/storageClass";
import { StorageClassCreatePage } from "./StorageClassCreatePage";
import { StorageClassDetailPage } from "./StorageClassDetailPage";

export { StorageClassFilesPage } from "../../pages/Storage";
export { StorageClassCreatePage };

type StorageStrings = ReturnType<typeof storageCopy>;

function StorageHeading({ s, onCreate }: { s: StorageStrings; onCreate: () => void }) {
  return (
    <div className="section-heading">
      <div>
        <span className="eyebrow">
          <HardDrive size={13} />
          {s.eyebrow}
        </span>
        <h2>{s.title}</h2>
        <p>{s.desc}</p>
      </div>
      <div className="section-actions">
        <button className="primary-button" onClick={onCreate}>
          <Plus size={17} />
          {s.createBtn}
        </button>
      </div>
    </div>
  );
}

function StorageOverview({
  classCount,
  providers,
  s,
}: {
  classCount: number;
  providers: string[];
  s: StorageStrings;
}) {
  return (
    <section className="storage-overview-grid" aria-label={s.overviewAria}>
      <div className="storage-overview-card purple">
        <span>
          <Database size={18} />
        </span>
        <div>
          <small>{s.storageClasses}</small>
          <strong>{classCount}</strong>
          <em>{s.availableConfigs}</em>
        </div>
      </div>
      <div className="storage-overview-card orange">
        <span>
          <Boxes size={18} />
        </span>
        <div>
          <small>{s.providers}</small>
          <strong>{providers.length}</strong>
          <em>{providers.join(" · ") || "—"}</em>
        </div>
      </div>
    </section>
  );
}

function StorageClassRow({
  storage,
  s,
  browseLabel,
  onSelect,
  onBrowseFiles,
  onEdit,
  onDelete,
}: {
  storage: StorageClass;
  s: StorageStrings;
  browseLabel: string;
  onSelect: () => void;
  onBrowseFiles: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  return (
    <tr>
      <td>
        <button
          className="storage-name-cell"
          onClick={onSelect}
          aria-label={`${s.viewStorageClass} ${storage.name}`}
        >
          <span>
            <HardDrive size={16} />
          </span>
          <span>
            <strong>{storage.name}</strong>
          </span>
        </button>
      </td>
      <td>
        <span className="storage-provider-chip">{storageProviderLabel(storage)}</span>
      </td>
      <td>
        <code className="inline-code">{storageLocation(storage)}</code>
      </td>
      <td>
        <span className="storage-description">{storage.description || "—"}</span>
      </td>
      <td className="storage-actions-col">
        <div className="row-actions">
          {storage.type === "s3" && (
            <button className="icon-button" title={browseLabel} onClick={onBrowseFiles}>
              <FolderOpen size={14} />
            </button>
          )}
          <button className="icon-button" title={s.editStorageClass} onClick={onEdit}>
            <Pencil size={14} />
          </button>
          <button className="icon-button danger" onClick={onDelete}>
            <Trash2 size={14} />
          </button>
        </div>
      </td>
    </tr>
  );
}

function StorageClassTable({
  rows,
  total,
  loading,
  failed,
  s,
  browseLabel,
  providerFilterCount,
  onOpenProviderFilter,
  onSelect,
  onBrowseFiles,
  onEdit,
  onDelete,
}: {
  rows: StorageClass[];
  total: number;
  loading: boolean;
  failed: boolean;
  s: StorageStrings;
  browseLabel: string;
  providerFilterCount: number;
  onOpenProviderFilter: (event: MouseEvent<HTMLButtonElement>) => void;
  onSelect: (id: string) => void;
  onBrowseFiles: (id: string) => void;
  onEdit: (storage: StorageClass) => void;
  onDelete: (storage: StorageClass) => void;
}) {
  return (
    <section
      className={`table-panel storage-class-table-panel refreshable-region${loading ? " is-refreshing" : ""}`}
      aria-busy={loading}
    >
      <div className="storage-table-heading">
        <div>
          <strong>{s.storageResources}</strong>
          <small>{s.manageBuckets}</small>
        </div>
        <span>{s.itemsCount(total)}</span>
      </div>
      <table>
        <thead>
          <tr>
            <th>{s.name}</th>
            <th>
              <ColumnFilterButton
                label={s.provider}
                selectedCount={providerFilterCount}
                onClick={onOpenProviderFilter}
              />
            </th>
            <th>{s.bucket}</th>
            <th>{s.description}</th>
            <th className="storage-actions-col">{s.actions}</th>
          </tr>
        </thead>
        <tbody>
          {total === 0 && (loading || !failed) && (
            <tr>
              <td colSpan={5} className="storage-empty-cell">
                {loading ? s.loading : s.noData}
              </td>
            </tr>
          )}
          {rows.map((storage) => (
            <StorageClassRow
              key={storage.id}
              storage={storage}
              s={s}
              browseLabel={browseLabel}
              onSelect={() => onSelect(storage.id)}
              onBrowseFiles={() => onBrowseFiles(storage.id)}
              onEdit={() => onEdit(storage)}
              onDelete={() => onDelete(storage)}
            />
          ))}
        </tbody>
      </table>
      <RefreshOverlay visible={loading} label={s.refreshingList} />
    </section>
  );
}

// A search matches the name, the provider or the location, as the table shows them.
function matchesStorage(storage: StorageClass, search: string, providers: string[]): boolean {
  const query = search.toLowerCase();
  const provider = storageProviderLabel(storage);
  return (
    [storage.name, provider, storageLocation(storage)].some((text) =>
      text.toLowerCase().includes(query),
    ) &&
    (providers.length === 0 || providers.includes(provider))
  );
}

function useStorageClasses(refreshKey: number) {
  const [classes, setClasses] = useState<StorageClass[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const refresh = async () => {
    if (loading) return;
    setLoading(true);
    try {
      const data = await storageClassesApi.list<StorageClass>();
      setClasses(Object.values(data).map(normalizeStorageClass));
      setError("");
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void refresh();
  }, [refreshKey]);

  const remove = async (storage: StorageClass) => {
    setError("");
    try {
      await storageClassesApi.remove(storage.id);
      void refresh();
    } catch (reason) {
      setError((reason as Error).message);
    }
  };

  return { classes, loading, error, refresh, remove };
}

// What the search, the provider filter and the page size leave of the storages, one page at a time.
function useStorageListing(classes: StorageClass[], zh: boolean) {
  const [search, setSearch] = useState("");
  const [providerFilter, setProviderFilter] = useState<string[]>([]);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  useEffect(() => setPage(1), [search, providerFilter, pageSize]);

  const providers = Array.from(new Set(classes.map(storageProviderLabel)));
  const matching = classes
    .filter((sc) => matchesStorage(sc, search, providerFilter))
    .sort((a, b) => a.name.localeCompare(b.name, zh ? "zh-CN" : "en", { numeric: true }));
  const totalPages = Math.max(1, Math.ceil(matching.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  return {
    search,
    setSearch,
    providers,
    providerFilter,
    setProviderFilter,
    total: matching.length,
    rows: matching.slice((currentPage - 1) * pageSize, currentPage * pageSize),
    currentPage,
    setPage,
    pageSize,
    setPageSize,
  };
}

export function StorageClassesPage({
  copy: c,
  selectedName,
  onSelect,
  onCreate,
  onBrowseFiles,
  refreshKey = 0,
}: {
  copy: Copy;
  selectedName?: string;
  onSelect: (name?: string) => void;
  onCreate: () => void;
  onBrowseFiles: (storageClass: string) => void;
  refreshKey?: number;
}) {
  const s = storageCopy(c);
  const zh = c === copy.zh;
  const { classes, loading, error, refresh, remove } = useStorageClasses(refreshKey);
  const listing = useStorageListing(classes, zh);
  const columnFilter = useColumnFilter();
  const [editingClass, setEditingClass] = useState<StorageClass | null>(null);

  const selected = classes.find((sc) => sc.id === selectedName);

  const handleDelete = async (storage: StorageClass) => {
    if (await confirmInPage(s.deleteConfirm(storage.name), s.deleteLabel, zh)) await remove(storage);
  };

  if (selected) {
    return (
      <StorageClassDetailPage copy={c} storageClass={selected} onBack={() => onSelect()} />
    );
  }

  return (
    <div className="page-content resource-page storage-class-page">
      <StorageHeading s={s} onCreate={onCreate} />
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      <StorageOverview classCount={classes.length} providers={listing.providers} s={s} />
      <PageToolbar
        placeholder={s.search}
        value={listing.search}
        onChange={listing.setSearch}
        count={listing.total}
        copy={c}
        onRefresh={refresh}
        refreshing={loading}
      />
      <StorageClassTable
        rows={listing.rows}
        total={listing.total}
        loading={loading}
        failed={Boolean(error)}
        s={s}
        browseLabel={c.files.eyebrow}
        providerFilterCount={listing.providerFilter.length}
        onOpenProviderFilter={columnFilter.openFor("provider")}
        onSelect={onSelect}
        onBrowseFiles={onBrowseFiles}
        onEdit={setEditingClass}
        onDelete={(storage) => void handleDelete(storage)}
      />
      <Pagination
        page={listing.currentPage}
        pageSize={listing.pageSize}
        total={listing.total}
        onPageChange={listing.setPage}
        onPageSizeChange={listing.setPageSize}
        zh={zh}
      />
      {columnFilter.openKey === "provider" && (
        <ColumnFilterPopover
          label={s.provider}
          options={listing.providers.map((p) => ({ value: p, label: p }))}
          selected={listing.providerFilter}
          onChange={listing.setProviderFilter}
          anchorRect={columnFilter.anchorRect}
          onClose={columnFilter.close}
          zh={zh}
        />
      )}
      {editingClass && (
        <StorageClassCreatePage
          copy={c}
          initialStorageClass={editingClass}
          onCreated={() => {
            setEditingClass(null);
            void refresh();
          }}
          onBack={() => setEditingClass(null)}
        />
      )}
    </div>
  );
}
