import type {
  StorageClass as OfficialStorageClass,
  StorageProvider,
} from "../../data";

/** "s3" 为 S3 兼容对象存储；"smb" 为 SMB/CIFS 共享（NAS）。 */
export type StorageType = "s3" | "smb" | "hostpath";

/** A storage as our Gateway lists it: the official fields and ours. */
export interface StorageClass extends OfficialStorageClass {
  type: StorageType;
  mount_endpoint?: string;
  /** A cluster's own mount endpoint, for example a cloud's internal address. */
  cluster_mount_endpoints?: Record<string, string>;
  prefix?: string;
  vfs_cache_mode?: "off" | "writes";
  mount_profile?: "default" | "read" | "archive";
  mount_options?: string[];
  /** Mount profile → StorageClass a volume choosing it gets. */
  profiles?: Record<string, string>;
  default_profile?: string;
  /** Host-path storage: the directory the selected nodes have mounted. */
  path?: string;
  fs_type?: string;
  effective_mount_options?: string[];
  effective_backend_options?: Record<string, string>;
  host: string;
  share: string;
  subPath: string;
  username: string;
  domain: string;
}

export type StorageClassFormState = {
  name: string;
  clusters: string[];
  type: StorageType;
  provider: StorageProvider;
  endpoint: string;
  mount_endpoint: string;
  cluster_mount_endpoints: Record<string, string>;
  prefix: string;
  vfs_cache_mode: "off" | "writes";
  mount_profile: "default" | "read" | "archive";
  mount_options: string[];
  region: string;
  bucket: string;
  access_key_id: string;
  access_key_secret: string;
  path_style: boolean;
  host: string;
  share: string;
  sub_path: string;
  username: string;
  password: string;
  domain: string;
  path: string;
  /** The file system type the directory must be on, as /proc/mounts lists it. */
  fs_type: string;
  description: string;
};

/** The request body the form submits: only the fields of its type. */
export function storageClassPayload(form: StorageClassFormState) {
  const base = {
    name: form.name.trim(),
    clusters: form.clusters,
    description: form.description,
  };
  if (form.type === "hostpath")
    return {
      ...base,
      type: "hostpath" as const,
      path: form.path.trim(),
      fs_type: form.fs_type.trim(),
    };
  if (form.type === "smb")
    return {
      ...base,
      type: "smb" as const,
      host: form.host,
      share: form.share,
      sub_path: form.sub_path,
      username: form.username,
      password: form.password,
      domain: form.domain,
    };
  return {
    ...base,
    type: "s3" as const,
    provider: form.provider,
    endpoint: form.endpoint,
    mount_endpoint: form.mount_endpoint,
    prefix: form.prefix,
    vfs_cache_mode: form.vfs_cache_mode,
    mount_profile: form.mount_profile,
    region: form.region,
    bucket: form.bucket,
    access_key_id: form.access_key_id,
    access_key_secret: form.access_key_secret,
    path_style: form.path_style,
    mount_options: form.mount_options.map((line) => line.trim()).filter(Boolean),
    // Only clusters the storage has, and only those given an address.
    cluster_mount_endpoints: Object.fromEntries(
      Object.entries(form.cluster_mount_endpoints)
        .map(([cluster, endpoint]) => [cluster, endpoint.trim()])
        .filter(
          ([cluster, endpoint]) => endpoint && form.clusters.includes(cluster),
        ),
    ),
  };
}

// A list entry as the Gateway sends it (storage_handler.go StorageClassData): core fields have no omitempty,
// while id/namespace and type-specific fork fields may be omitted.
export function normalizeStorageClass(raw: StorageClass): StorageClass {
  return {
    ...raw,
    id: raw.id ?? raw.name,
    namespace: raw.namespace ?? "default",
    clusters: raw.clusters ?? [],
    type: raw.type ?? "s3",
    mount_endpoint: raw.mount_endpoint ?? "",
    cluster_mount_endpoints: raw.cluster_mount_endpoints ?? {},
    profiles: raw.profiles ?? {},
    default_profile: raw.default_profile ?? "default",
    path: raw.path ?? "",
    fs_type: raw.fs_type ?? "",
    prefix: raw.prefix ?? "",
    vfs_cache_mode: raw.vfs_cache_mode === "off" ? "off" : "writes",
    mount_profile: raw.mount_profile ?? "default",
    mount_options: raw.mount_options ?? [],
    effective_mount_options: raw.effective_mount_options ?? [],
    effective_backend_options: raw.effective_backend_options ?? {},
    host: raw.host ?? "",
    share: raw.share ?? "",
    subPath: raw.subPath ?? "",
    username: raw.username ?? "",
    domain: raw.domain ?? "",
  };
}

export function storageClassToForm(
  storageClass?: StorageClass,
): StorageClassFormState {
  const accessKeyID = storageClass?.accessKeyId ?? "";
  return {
    name: storageClass?.name ?? "",
    clusters: storageClass?.clusters ?? [],
    type: storageClass?.type ?? "s3",
    provider: storageClass?.provider ?? "",
    endpoint: storageClass?.endpoint ?? "",
    mount_endpoint: storageClass?.mount_endpoint ?? "",
    cluster_mount_endpoints: {
      ...(storageClass?.cluster_mount_endpoints ?? {}),
    },
    prefix: storageClass?.prefix ?? "",
    vfs_cache_mode: storageClass?.vfs_cache_mode === "off" ? "off" : "writes",
    mount_profile: storageClass?.mount_profile ?? "default",
    mount_options: [...(storageClass?.mount_options ?? [])],
    region: storageClass?.region ?? "",
    bucket: storageClass?.bucket ?? "",
    access_key_id: accessKeyID,
    access_key_secret: "",
    path_style: storageClass?.pathStyle ?? false,
    host: storageClass?.host ?? "",
    share: storageClass?.share ?? "",
    sub_path: storageClass?.subPath ?? "",
    username: storageClass?.username ?? "",
    password: "",
    domain: storageClass?.domain ?? "",
    path: storageClass?.path ?? "",
    fs_type: storageClass?.fs_type ?? "",
    description: storageClass?.description ?? "",
  };
}

/** The volume a Job or Addon declares to mount the storage. */
export function storageVolumeExample(name: string, profile?: string): string {
  return [
    "volumes:",
    "  - name: data",
    "    csi:",
    "      driver: storage.rlark.io",
    "      volumeAttributes:",
    `        storage: ${name}`,
    ...(profile ? [`        profile: ${profile}`] : []),
    "containers:",
    "  - name: main",
    "    volumeMounts:",
    "      - name: data",
    "        mountPath: /mnt/data",
    "        subPath: my-dir",
  ].join("\n");
}
