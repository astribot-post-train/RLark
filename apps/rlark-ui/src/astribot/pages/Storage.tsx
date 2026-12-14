import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  AlertCircle,
  Boxes,
  ChevronRight,
  Database,
  FolderOpen,
  HardDrive,
  Link2,
  Pencil,
  Plus,
  Trash2,
  X,
} from "lucide-react";
import { ApiError, errorMessage } from "../../api";
import { clustersApi, storageClassesApi } from "../../backend";
import { type StorageProvider } from "../../data";
import { copy, type Copy } from "../../i18n";
import {
  ColumnFilterButton,
  PageToolbar,
  Pagination,
  RefreshOverlay,
  useColumnFilter,
} from "../../components/shared";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { storageCopy } from "../i18n";
import { S3StorageFields } from "../components/S3StorageFields";
import { SmbStorageFields } from "../components/SmbStorageFields";
import {
  smbLocation,
  storageLocation,
  storageProviderLabel,
} from "../lib/smbStorage";
import {
  normalizeStorageClass,
  storageClassPayload,
  storageClassToForm,
  storageVolumeExample,
  type StorageClass,
  type StorageClassFormState,
  type StorageType,
} from "../lib/storageClass";

export { StorageClassFilesPage } from "../../pages/Storage";

type ProviderOption = {
  name: string;
  value: string;
};

type GatewayErrorBody = {
  code?: string;
  details?: { fields?: string[] };
};

function storageClassSubmissionError(
  error: unknown,
  s: ReturnType<typeof storageCopy>,
  zh: boolean,
  fallback: string,
) {
  if (!(error instanceof ApiError)) return fallback;

  const body = error.body as GatewayErrorBody | undefined;
  if (body?.code === "STORAGE_CLASS_REQUIRED_FIELDS") {
    const labelMap: Record<string, string> = {
      name: s.name,
      bucket: s.bucket,
      access_key_secret: s.accessKeySecret,
      host: s.host,
      share: s.share,
      username: s.username,
      password: s.password,
    };
    const labels = (body.details?.fields ?? [])
      .filter((field) => field in labelMap)
      .map((field) => labelMap[field]);
    if (labels.length > 0) {
      return zh
        ? `请填写必填字段：${labels.join("、")}。`
        : `Required fields: ${labels.join(", ")}.`;
    }
  }

  return errorMessage(error.body) || error.message || fallback;
}

function storageBadgeLabel(
  storageClass: StorageClass,
  s: ReturnType<typeof storageCopy>,
  zh: boolean,
): string {
  if (storageClass.type === "hostpath") return s.typeHostPath;
  if (storageClass.type === "smb") return "SMB / NAS";
  if (storageClass.pathStyle) {
    return zh ? "Path Style 已启用" : "Path Style enabled";
  }
  return zh ? "标准访问模式" : "Standard access";
}

function submitButtonLabel(
  submitting: boolean,
  isEdit: boolean,
  createBtn: string,
  zh: boolean,
): string {
  if (submitting) {
    if (isEdit) return zh ? "保存中..." : "Saving...";
    return zh ? "创建中..." : "Creating...";
  }
  if (isEdit) return zh ? "保存修改" : "Save changes";
  return createBtn;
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
  const [realClasses, setRealClasses] = useState<StorageClass[]>([]);
  const [loading, setLoading] = useState(false);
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
      const list: StorageClass[] = Object.values(
        data as Record<string, StorageClass>,
      ).map(normalizeStorageClass);
      setRealClasses(list);
    } catch {
      setRealClasses([]);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchClasses();
  }, [refreshKey]);

  useEffect(() => setPage(1), [search, providerFilter, pageSize]);

  const handleDelete = async (id: string, name: string) => {
    if (
      !confirm(
        zh ? `确定删除存储类 "${name}" 吗?` : `Delete storage class "${name}"?`,
      )
    )
      return;
    try {
      await storageClassesApi.remove(id || name);
      fetchClasses();
    } catch (e) {
      console.error("Failed to delete storage class:", e);
    }
  };

  if (selected) {
    return (
      <StorageClassDetailPage
        copy={c}
        storageClass={selected}
        onBack={() => onSelect()}
      />
    );
  }

  const filtered = realClasses.filter((sc) => {
    const query = search.toLowerCase();
    const matchesSearch =
      sc.name.toLowerCase().includes(query) ||
      storageProviderLabel(sc).toLowerCase().includes(query) ||
      storageLocation(sc).toLowerCase().includes(query);
    const providerHit =
      providerFilter.length === 0 ||
      providerFilter.includes(storageProviderLabel(sc));
    return matchesSearch && providerHit;
  });
  const providers = Array.from(
    new Set(realClasses.map((sc) => storageProviderLabel(sc))),
  );
  const sortedClasses = [...filtered].sort((a, b) =>
    a.name.localeCompare(b.name, zh ? "zh-CN" : "en", { numeric: true }),
  );
  const totalPages = Math.max(1, Math.ceil(sortedClasses.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  const pagedClasses = sortedClasses.slice(
    (currentPage - 1) * pageSize,
    currentPage * pageSize,
  );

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
      <section
        className="storage-overview-grid"
        aria-label={zh ? "存储资源概况" : "Storage overview"}
      >
        <div className="storage-overview-card purple">
          <span>
            <Database size={18} />
          </span>
          <div>
            <small>{zh ? "存储类" : "Storage classes"}</small>
            <strong>{realClasses.length}</strong>
            <em>{zh ? "个可用存储配置" : "available configurations"}</em>
          </div>
        </div>
        <div className="storage-overview-card orange">
          <span>
            <Boxes size={18} />
          </span>
          <div>
            <small>{zh ? "存储提供商" : "Providers"}</small>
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
            <strong>{zh ? "存储资源" : "Storage resources"}</strong>
            <small>
              {zh
                ? "管理存储桶和访问配置"
                : "Manage buckets and access settings"}
            </small>
          </div>
          <span>
            {zh ? `共 ${filtered.length} 项` : `${filtered.length} items`}
          </span>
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
              <th className="storage-actions-col">{zh ? "操作" : "Actions"}</th>
            </tr>
          </thead>
          <tbody>
            {filtered.length === 0 && (
              <tr>
                <td colSpan={5} className="storage-empty-cell">
                  {loading ? (zh ? "加载中..." : "Loading...") : s.noData}
                </td>
              </tr>
            )}
            {pagedClasses.map((sc) => (
              <tr key={sc.id}>
                <td>
                  <button
                    className="storage-name-cell"
                    onClick={() => onSelect(sc.id)}
                    aria-label={`${zh ? "查看存储类" : "View storage class"} ${sc.name}`}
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
                  <span className="storage-provider-chip">
                    {storageProviderLabel(sc)}
                  </span>
                </td>
                <td>
                  <code className="inline-code">{storageLocation(sc)}</code>
                </td>
                <td>
                  <span className="storage-description">
                    {sc.description || "—"}
                  </span>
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
                      title={zh ? "编辑存储类" : "Edit storage class"}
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
        <RefreshOverlay
          visible={loading}
          label={zh ? "正在刷新存储类列表" : "Refreshing storage class list"}
        />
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

export function StorageClassDetailPage({
  copy: c,
  storageClass,
  onBack,
}: {
  copy: Copy;
  storageClass: StorageClass;
  onBack: () => void;
}) {
  const s = storageCopy(c);
  const zh = c === copy.zh;
  return (
    <div className="page-content resource-page storage-detail-page">
      <div className="section-heading storage-detail-hero">
        <div>
          <button
            type="button"
            className="plain-button back-button"
            onClick={onBack}
          >
            ← {zh ? "返回存储列表" : "Back to storage"}
          </button>
          <span className="eyebrow">
            <HardDrive size={13} />
            {s.eyebrow}
          </span>
          <h2>{storageClass.name}</h2>
          <p>
            {storageProviderLabel(storageClass)} ·{" "}
            {storageLocation(storageClass)}
          </p>
          <div className="storage-detail-badges">
            <span>{storageClass.namespace}</span>
            <span>{storageBadgeLabel(storageClass, s, zh)}</span>
          </div>
        </div>
      </div>
      <div className="node-detail-body storage-detail-layout">
        <section className="node-detail-section storage-detail-panel">
          <span className="node-detail-label">
            <Database size={15} />
            {s.basicInfo}
          </span>
          <p className="storage-detail-section-copy">
            {zh
              ? "存储资源的归属与基础配置"
              : "Ownership and base configuration"}
          </p>
          <div className="node-detail-grid storage-detail-info-grid">
            <div>
              <span className="muted">{s.provider}</span>
              <strong>{storageProviderLabel(storageClass)}</strong>
            </div>
            {storageClass.type === "hostpath" ? (
              <>
                <div>
                  <span className="muted">{s.hostPath}</span>
                  <strong>{storageClass.path || "—"}</strong>
                </div>
                <div>
                  <span className="muted">{s.fsType}</span>
                  <strong>{storageClass.fs_type || "—"}</strong>
                </div>
              </>
            ) : storageClass.type === "smb" ? (
              <>
                <div>
                  <span className="muted">{s.share}</span>
                  <strong>{smbLocation(storageClass)}</strong>
                </div>
                <div>
                  <span className="muted">{s.username}</span>
                  <strong>{storageClass.username || "—"}</strong>
                </div>
              </>
            ) : (
              <>
                <div>
                  <span className="muted">{s.bucket}</span>
                  <strong>{storageClass.bucket}</strong>
                </div>
                <div>
                  <span className="muted">{s.region}</span>
                  <strong>{storageClass.region || "—"}</strong>
                </div>
              </>
            )}
            <div>
              <span className="muted">{s.createdAt}</span>
              <strong>{storageClass.createdAt || "—"}</strong>
            </div>
          </div>
        </section>
        <section className="node-detail-section storage-detail-panel">
          <span className="node-detail-label">
            <Link2 size={15} />
            {s.connection}
          </span>
          <p className="storage-detail-section-copy">
            {zh ? "访问端点与连接方式" : "Endpoint and connection mode"}
          </p>
          <div className="node-detail-grid storage-detail-info-grid">
            {storageClass.type === "hostpath" ? (
              <div>
                <span className="muted">{zh ? "集群" : "Clusters"}</span>
                <strong>{storageClass.clusters.join(", ") || "—"}</strong>
              </div>
            ) : storageClass.type === "smb" ? (
              <>
                <div>
                  <span className="muted">{s.host}</span>
                  <strong>{storageClass.host || "—"}</strong>
                </div>
                <div>
                  <span className="muted">{s.domain}</span>
                  <strong>{storageClass.domain || "—"}</strong>
                </div>
              </>
            ) : (
              <>
                <div>
                  <span className="muted">{s.endpoint}</span>
                  <strong>{storageClass.endpoint || "—"}</strong>
                </div>
                <div>
                  <span className="muted">{s.mountEndpoint}</span>
                  <strong>
                    {storageClass.mount_endpoint ||
                      storageClass.endpoint ||
                      "—"}
                  </strong>
                </div>
                {Object.entries(storageClass.cluster_mount_endpoints ?? {})
                  .length > 0 && (
                  <div>
                    <span className="muted">{s.clusterEndpoints}</span>
                    <pre>
                      {Object.entries(
                        storageClass.cluster_mount_endpoints ?? {},
                      )
                        .map(([cluster, endpoint]) => `${cluster}: ${endpoint}`)
                        .join("\n")}
                    </pre>
                  </div>
                )}
                <div>
                  <span className="muted">{s.pathStyle}</span>
                  <strong>
                    {storageClass.pathStyle
                      ? zh
                        ? "启用"
                        : "Enabled"
                      : zh
                        ? "禁用"
                        : "Disabled"}
                  </strong>
                </div>
                <div>
                  <span className="muted">{s.prefix}</span>
                  <strong>{storageClass.prefix || "—"}</strong>
                </div>
                <div>
                  <span className="muted">{s.vfsCacheMode}</span>
                  <strong>{storageClass.vfs_cache_mode}</strong>
                </div>
                <div>
                  <span className="muted">
                    {zh ? "挂载配置" : "Mount profile"}
                  </span>
                  <strong>{storageClass.mount_profile}</strong>
                </div>
                <div>
                  <span className="muted">
                    {zh
                      ? "生效选项（新挂载）"
                      : "Effective options (new mounts)"}
                  </span>
                  <pre>
                    {[
                      ...(storageClass.effective_mount_options || []),
                      ...Object.entries(
                        storageClass.effective_backend_options || {},
                      ).map(([key, value]) => `${key}=${value}`),
                    ].join("\n")}
                  </pre>
                </div>
              </>
            )}
            <div>
              <span className="muted">{s.description}</span>
              <strong>{storageClass.description || "—"}</strong>
            </div>
          </div>
        </section>
        <section className="node-detail-section storage-detail-panel">
          <span className="node-detail-label">
            <HardDrive size={15} />
            {s.usage}
          </span>
          <p className="storage-detail-section-copy">{s.usageHint}</p>
          <div className="node-detail-grid storage-detail-info-grid">
            <div>
              <span className="muted">{s.profiles}</span>
              <pre>
                {Object.entries(storageClass.profiles ?? {})
                  .map(
                    ([profile, className]) =>
                      `${profile}${profile === storageClass.default_profile ? " *" : ""}: ${className}`,
                  )
                  .join("\n") ||
                  (storageClass.type === "hostpath" ? "default, read" : "—")}
              </pre>
            </div>
            <div>
              <span className="muted">YAML</span>
              <pre>{storageVolumeExample(storageClass.name)}</pre>
            </div>
          </div>
        </section>
      </div>
    </div>
  );
}

export function StorageClassCreatePage({
  copy: c,
  onBack,
  onCreated,
  initialStorageClass,
}: {
  copy: Copy;
  onBack: () => void;
  onCreated?: () => void;
  initialStorageClass?: StorageClass;
}) {
  const s = storageCopy(c);
  const zh = c === copy.zh;
  const isEdit = Boolean(initialStorageClass);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [form, setForm] = useState<StorageClassFormState>(() =>
    storageClassToForm(initialStorageClass),
  );
  const [providerOptions, setProviderOptions] = useState<ProviderOption[]>([]);
  const [clusterOptions, setClusterOptions] = useState<
    Array<{ id: string; name: string }>
  >([]);
  const [clustersMenuOpen, setClustersMenuOpen] = useState(false);
  const clustersMenuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setForm(storageClassToForm(initialStorageClass));
  }, [initialStorageClass]);

  // Providers must use the backend canonical names so rclone recognizes them.
  useEffect(() => {
    let cancelled = false;
    Promise.all([
      storageClassesApi.providers().catch(() => []),
      clustersApi
        .list<{ id?: string; name?: string }>()
        .catch(() => []),
    ]).then(([providers, clusters]) => {
      if (cancelled) return;
      setProviderOptions(
        providers
          .map((provider) => ({
            name: provider.name ?? provider.value ?? "",
            value: provider.value ?? "",
          }))
          .filter((provider) => provider.value),
      );
      setClusterOptions(
        clusters
          .map((cluster) => {
            const id = cluster.id || cluster.name || "";
            return { id, name: cluster.name || id };
          })
          .filter((cluster) => cluster.id),
      );
    });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    const handlePointerDown = (event: PointerEvent) => {
      if (
        clustersMenuRef.current &&
        !clustersMenuRef.current.contains(event.target as Node)
      ) {
        setClustersMenuOpen(false);
      }
    };
    document.addEventListener("pointerdown", handlePointerDown);
    return () => document.removeEventListener("pointerdown", handlePointerDown);
  }, []);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        if (clustersMenuOpen) {
          setClustersMenuOpen(false);
          return;
        }
        if (!submitting) onBack();
      }
    };
    document.addEventListener("keydown", handleKeyDown);
    return () => document.removeEventListener("keydown", handleKeyDown);
  }, [clustersMenuOpen, onBack, submitting]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setError("");
    const payload = storageClassPayload(form);
    try {
      if (isEdit)
        await storageClassesApi.update(initialStorageClass!.name, payload);
      else await storageClassesApi.create(payload);
      onCreated?.();
      onBack();
    } catch (err) {
      setError(storageClassSubmissionError(err, s, zh, s.createFailed));
    } finally {
      setSubmitting(false);
    }
  };

  const clusterCountLabel =
    form.clusters.length === 0
      ? zh
        ? "请选择集群"
        : "Select clusters"
      : zh
        ? `已选择 ${form.clusters.length} 个集群`
        : `${form.clusters.length} cluster${form.clusters.length === 1 ? "" : "s"} selected`;

  return (
    // Keep backdrop clicks from discarding unsaved form input; close via button or Escape.
    <div className="modal-backdrop storage-create-backdrop">
      <div
        className="modal storage-create-modal"
        role="dialog"
        aria-modal="true"
      >
        <div className="modal-head storage-create-head">
          <div>
            <span className="eyebrow">
              <HardDrive size={13} />
              {s.eyebrow}
            </span>
            <h2>
              {isEdit ? (zh ? "编辑存储类" : "Edit storage class") : s.createTitle}
            </h2>
            <p>
              {isEdit
                ? zh
                  ? "调整对象存储配置和访问参数。"
                  : "Update object storage settings and access parameters."
                : s.desc}
            </p>
          </div>
          <button
            type="button"
            className="icon-button storage-create-close"
            aria-label={zh ? "关闭" : "Close"}
            onClick={onBack}
          >
            <X size={18} />
          </button>
        </div>
        <form onSubmit={handleSubmit} className="storage-create-form">
          <div className="form-section">
            <strong>{s.basicInfo}</strong>
            <div className="form-grid">
              <label>
                {s.name} *
                <input
                  required
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder="ks3"
                />
                {isEdit && <span className="muted">{s.renameHint}</span>}
              </label>
              <label>
                {s.type} *
                <select
                  required
                  disabled={isEdit}
                  value={form.type}
                  onChange={(e) =>
                    setForm({ ...form, type: e.target.value as StorageType })
                  }
                >
                  <option value="s3">{s.typeS3}</option>
                  <option value="smb">{s.typeSMB}</option>
                  <option value="hostpath">{s.typeHostPath}</option>
                </select>
              </label>
              {form.type === "s3" && (
                <label>
                  {s.provider} *
                  <select
                    required
                    value={form.provider}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        provider: e.target.value as StorageProvider,
                      })
                    }
                  >
                    <option value="">{zh ? "请选择" : "Select"}</option>
                    {providerOptions.map((p, index) => (
                      <option key={`${p.value}-${index}`} value={p.value}>
                        {p.name}
                      </option>
                    ))}
                    {form.provider &&
                      !providerOptions.some(
                        (p) => p.value === form.provider,
                      ) && (
                        <option value={form.provider}>{form.provider}</option>
                      )}
                  </select>
                </label>
              )}
            </div>
          </div>
          <div className="form-section">
            <strong>{zh ? "关联集群" : "Associated clusters"}</strong>
            <div className="registry-cluster-select" ref={clustersMenuRef}>
              <button
                type="button"
                className="registry-cluster-trigger"
                aria-expanded={clustersMenuOpen}
                aria-haspopup="listbox"
                onClick={() => setClustersMenuOpen((open) => !open)}
              >
                <span>{clusterCountLabel}</span>
                <ChevronRight
                  size={16}
                  className={clustersMenuOpen ? "open" : ""}
                />
              </button>
              {clustersMenuOpen && (
                <div className="registry-cluster-options" role="listbox">
                  {Array.from(
                    new Set([
                      ...clusterOptions.map((cluster) => cluster.id),
                      ...form.clusters,
                    ]),
                  )
                    .sort()
                    .map((id) => {
                      const option = clusterOptions.find(
                        (cluster) => cluster.id === id,
                      );
                      return (
                        <label
                          key={id}
                          className={form.clusters.includes(id) ? "active" : ""}
                        >
                          <input
                            type="checkbox"
                            checked={form.clusters.includes(id)}
                            onChange={() =>
                              setForm({
                                ...form,
                                clusters: form.clusters.includes(id)
                                  ? form.clusters.filter(
                                      (cluster) => cluster !== id,
                                    )
                                  : [...form.clusters, id].sort(),
                              })
                            }
                          />
                          <span>
                            <strong>{option?.name || id}</strong>
                          </span>
                        </label>
                      );
                    })}
                  {clusterOptions.length === 0 &&
                    form.clusters.length === 0 && (
                      <p>{zh ? "暂无可选集群" : "No clusters available"}</p>
                    )}
                </div>
              )}
            </div>
          </div>
          {form.type === "smb" && (
            <SmbStorageFields
              copy={c}
              zh={zh}
              isEdit={isEdit}
              value={form}
              onChange={(patch) => setForm({ ...form, ...patch })}
            />
          )}
          {form.type === "hostpath" && (
            <div className="form-section">
              <strong>{s.connection}</strong>
              <div className="form-grid">
                <label>
                  {s.hostPath} *
                  <input
                    required
                    value={form.path}
                    onChange={(e) => setForm({ ...form, path: e.target.value })}
                    placeholder="/mnt/xc_kpfs/regular/post_train"
                  />
                  <span className="muted">{s.hostPathHint}</span>
                </label>
                <label className="field">
                  {s.fsType}
                  <input
                    value={form.fs_type}
                    onChange={(e) =>
                      setForm({ ...form, fs_type: e.target.value })
                    }
                    placeholder="kingstorage"
                  />
                  <span className="muted">{s.fsTypeHint}</span>
                </label>
              </div>
            </div>
          )}
          {form.type === "s3" && (
            <S3StorageFields
              copy={c}
              zh={zh}
              isEdit={isEdit}
              value={form}
              onChange={(patch) => setForm({ ...form, ...patch })}
            />
          )}
          <div className="form-section">
            <label>
              {s.description}
              <textarea
                value={form.description}
                onChange={(e) =>
                  setForm({ ...form, description: e.target.value })
                }
                placeholder={
                  zh
                    ? "描述存储类的用途和特性"
                    : "Describe the purpose and characteristics of the storage class"
                }
                rows={3}
              />
            </label>
          </div>
          {error && (
            <div className="storage-create-error" role="alert">
              <AlertCircle size={18} aria-hidden="true" />
              <span>{error}</span>
              <button
                type="button"
                className="storage-create-error-close"
                aria-label={zh ? "关闭错误提示" : "Dismiss error"}
                onClick={() => setError("")}
              >
                <X size={16} aria-hidden="true" />
              </button>
            </div>
          )}
          <div className="form-actions">
            <button type="button" className="secondary-button" onClick={onBack}>
              {zh ? "取消" : "Cancel"}
            </button>
            <button
              type="submit"
              className="primary-button"
              disabled={submitting}
            >
              <Plus size={17} />
              {submitButtonLabel(submitting, isEdit, s.createBtn, zh)}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
