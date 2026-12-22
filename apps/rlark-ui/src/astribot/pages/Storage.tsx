import { useEffect, useMemo, useState } from "react";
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
export { StorageClassCreatePage, StorageClassDetailPage };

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
  const [realClasses, setRealClasses] = useState<StorageClass[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [providerFilter, setProviderFilter] = useState<string[]>([]);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const columnFilter = useColumnFilter();
  const [editingClass, setEditingClass] = useState<StorageClass | null>(null);

  const selected = useMemo(
    () => realClasses.find((sc) => sc.id === selectedName),
    [realClasses, selectedName],
  );

  const fetchClasses = async () => {
    if (loading) return;
    setLoading(true);
    try {
      const data = await storageClassesApi.list();
      const list: StorageClass[] = Object.values(data as Record<string, StorageClass>).map(
        normalizeStorageClass,
      );
      setRealClasses(list);
      setError("");
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchClasses();
  }, [refreshKey]);

  useEffect(() => setPage(1), [search, providerFilter, pageSize]);

  const handleDelete = async (id: string, name: string) => {
    if (!(await confirmInPage(s.deleteConfirm(name), s.deleteLabel, zh))) return;
    setError("");
    try {
      await storageClassesApi.remove(id || name);
      fetchClasses();
    } catch (reason) {
      setError((reason as Error).message);
    }
  };

  if (selected) {
    return (
      <StorageClassDetailPage copy={c} storageClass={selected} onBack={() => onSelect()} />
    );
  }

  const filtered = realClasses.filter((sc) => {
    const query = search.toLowerCase();
    const matchesSearch =
      sc.name.toLowerCase().includes(query) ||
      storageProviderLabel(sc).toLowerCase().includes(query) ||
      storageLocation(sc).toLowerCase().includes(query);
    const providerHit =
      providerFilter.length === 0 || providerFilter.includes(storageProviderLabel(sc));
    return matchesSearch && providerHit;
  });
  const providers = Array.from(new Set(realClasses.map((sc) => storageProviderLabel(sc))));
  const sortedClasses = [...filtered].sort((a, b) =>
    a.name.localeCompare(b.name, zh ? "zh-CN" : "en", { numeric: true }),
  );
  const totalPages = Math.max(1, Math.ceil(sortedClasses.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  const pagedClasses = sortedClasses.slice((currentPage - 1) * pageSize, currentPage * pageSize);

  return (
    <div className="page-content resource-page storage-class-page">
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
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      <section className="storage-overview-grid" aria-label={s.overviewAria}>
        <div className="storage-overview-card purple">
          <span>
            <Database size={18} />
          </span>
          <div>
            <small>{s.storageClasses}</small>
            <strong>{realClasses.length}</strong>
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
      <PageToolbar
        placeholder={s.search}
        value={search}
        onChange={setSearch}
        count={filtered.length}
        copy={c}
        onRefresh={fetchClasses}
        refreshing={loading}
      />
      <section
        className={`table-panel storage-class-table-panel refreshable-region${loading ? " is-refreshing" : ""}`}
        aria-busy={loading}
      >
        <div className="storage-table-heading">
          <div>
            <strong>{s.storageResources}</strong>
            <small>{s.manageBuckets}</small>
          </div>
          <span>{s.itemsCount(filtered.length)}</span>
        </div>
        <table>
          <thead>
            <tr>
              <th>{s.name}</th>
              <th>
                <ColumnFilterButton
                  label={s.provider}
                  selectedCount={providerFilter.length}
                  onClick={columnFilter.openFor("provider")}
                />
              </th>
              <th>{s.bucket}</th>
              <th>{s.description}</th>
              <th className="storage-actions-col">{s.actions}</th>
            </tr>
          </thead>
          <tbody>
            {filtered.length === 0 && (loading || !error) && (
              <tr>
                <td colSpan={5} className="storage-empty-cell">
                  {loading ? s.loading : s.noData}
                </td>
              </tr>
            )}
            {pagedClasses.map((sc) => (
              <tr key={sc.id}>
                <td>
                  <button
                    className="storage-name-cell"
                    onClick={() => onSelect(sc.id)}
                    aria-label={`${s.viewStorageClass} ${sc.name}`}
                  >
                    <span>
                      <HardDrive size={16} />
                    </span>
                    <span>
                      <strong>{sc.name}</strong>
                    </span>
                  </button>
                </td>
                <td>
                  <span className="storage-provider-chip">{storageProviderLabel(sc)}</span>
                </td>
                <td>
                  <code className="inline-code">{storageLocation(sc)}</code>
                </td>
                <td>
                  <span className="storage-description">{sc.description || "—"}</span>
                </td>
                <td className="storage-actions-col">
                  <div className="row-actions">
                    {sc.type === "s3" && (
                      <button
                        className="icon-button"
                        title={c.files.eyebrow}
                        onClick={(e) => {
                          e.stopPropagation();
                          onBrowseFiles(sc.id);
                        }}
                      >
                        <FolderOpen size={14} />
                      </button>
                    )}
                    <button
                      className="icon-button"
                      title={s.editStorageClass}
                      onClick={(e) => {
                        e.stopPropagation();
                        setEditingClass(sc);
                      }}
                    >
                      <Pencil size={14} />
                    </button>
                    <button
                      className="icon-button danger"
                      onClick={(e) => {
                        e.stopPropagation();
                        handleDelete(sc.id, sc.name);
                      }}
                    >
                      <Trash2 size={14} />
                    </button>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        <RefreshOverlay visible={loading} label={s.refreshingList} />
      </section>
      <Pagination
        page={currentPage}
        pageSize={pageSize}
        total={filtered.length}
        onPageChange={setPage}
        onPageSizeChange={setPageSize}
        zh={zh}
      />
      {columnFilter.openKey === "provider" && (
        <ColumnFilterPopover
          label={s.provider}
          options={providers.map((p) => ({ value: p, label: p }))}
          selected={providerFilter}
          onChange={setProviderFilter}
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
            fetchClasses();
          }}
          onBack={() => setEditingClass(null)}
        />
      )}
    </div>
  );
}
