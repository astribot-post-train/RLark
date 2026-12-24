import type { StorageClass as OfficialStorageClass } from "../../data";
import { STORAGE_DRIVER } from "./storageVolume.js";

/** "s3": S3-compatible object storage; "smb": an SMB/CIFS share (NAS); "hostpath": a directory nodes have mounted. */
export type StorageType = "s3" | "smb" | "hostpath";

/** A storage as our Gateway lists it: the official fields and ours. */
export interface StorageClass extends OfficialStorageClass {
  type: StorageType;
  mount_endpoint: string;
  /** A cluster's own mount endpoint, for example a cloud's internal address. */
  cluster_mount_endpoints: Record<string, string>;
  prefix: string;
  vfs_cache_mode: "off" | "writes";
  mount_profile: "default" | "read" | "archive";
  mount_options: string[];
  /** Mount profile → StorageClass a volume choosing it gets. */
  profiles: Record<string, string>;
  default_profile: string;
  /** Host-path storage: the directory the selected nodes have mounted. */
  path: string;
  /** The file system type the directory must be on, as /proc/mounts lists it. */
  fs_type: string;
  effective_mount_options: string[];
  effective_backend_options: Record<string, string>;
  host: string;
  share: string;
  subPath: string;
  username: string;
  domain: string;
}

// The form edits these under the names the Gateway lists them by; it takes the rest under other names, and the
// secrets are only ever sent.
type ListedFormField =
  | "name" | "clusters" | "type" | "description"
  | "provider" | "endpoint" | "mount_endpoint" | "cluster_mount_endpoints" | "region" | "bucket" | "prefix"
  | "vfs_cache_mode" | "mount_profile" | "mount_options"
  | "host" | "share" | "username" | "domain"
  | "path" | "fs_type";

export type StorageClassFormState = Pick<StorageClass, ListedFormField> & {
  access_key_id: string;
  access_key_secret: string;
  path_style: boolean;
  sub_path: string;
  password: string;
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

export const blankStorageClass: StorageClass = {
  id: "",
  name: "",
  namespace: "default",
  clusters: [],
  type: "s3",
  provider: "",
  endpoint: "",
  region: "",
  bucket: "",
  accessKeyId: "",
  pathStyle: false,
  description: "",
  createdAt: "",
  mount_endpoint: "",
  cluster_mount_endpoints: {},
  prefix: "",
  vfs_cache_mode: "writes",
  mount_profile: "default",
  mount_options: [],
  profiles: {},
  default_profile: "default",
  path: "",
  fs_type: "",
  effective_mount_options: [],
  effective_backend_options: {},
  host: "",
  share: "",
  subPath: "",
  username: "",
  domain: "",
};

// A list entry as the Gateway sends it (storage_handler.go StorageClassData): it has no id, leaves out the empty
// type-specific fields, and an empty list is null.
export function normalizeStorageClass(raw: StorageClass): StorageClass {
  return {
    ...blankStorageClass,
    ...raw,
    id: raw.name,
    clusters: raw.clusters ?? [],
    mount_options: raw.mount_options ?? [],
    effective_mount_options: raw.effective_mount_options ?? [],
  };
}

export function storageClassToForm(
  storageClass: StorageClass = blankStorageClass,
): StorageClassFormState {
  return {
    ...storageClass,
    cluster_mount_endpoints: { ...storageClass.cluster_mount_endpoints },
    mount_options: [...storageClass.mount_options],
    access_key_id: storageClass.accessKeyId,
    access_key_secret: "",
    path_style: storageClass.pathStyle,
    sub_path: storageClass.subPath,
    password: "",
  };
}

/** The "provider" of a list or detail row: an SMB share has none of its own and says SMB. */
export function storageProviderLabel(storageClass: Pick<StorageClass, "type" | "provider">): string {
  if (storageClass.type === "hostpath") return "Host path";
  return storageClass.type === "smb" ? "SMB" : storageClass.provider;
}

/** An SMB storage as //host/share/subPath. */
export function smbLocation({ host, share, subPath }: Pick<StorageClass, "host" | "share" | "subPath">): string {
  return `//${[host, share, subPath].filter(Boolean).join("/")}`;
}

/** The "location" of a list or detail row: the directory, the share's path, or the bucket and its prefix. */
export function storageLocation(storageClass: StorageClass): string {
  if (storageClass.type === "hostpath") return storageClass.path;
  if (storageClass.type === "smb") return smbLocation(storageClass);
  return [storageClass.bucket, storageClass.prefix].filter(Boolean).join("/");
}

/** The volume a Job or Addon declares to mount the storage. */
export function storageVolumeExample(name: string, profile?: string): string {
  return [
    "volumes:",
    "  - name: data",
    "    csi:",
    `      driver: ${STORAGE_DRIVER}`,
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
