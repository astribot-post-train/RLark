import type { CRDVolume } from "../../crdModels";
import type { MountType } from "../../data";
import { storageClassesApi } from "../../backend.js";
import { bilingual } from "../i18n.js";

/** The CSI driver name with which a volume names an RLark storage. */
export const STORAGE_DRIVER = "storage.rlark.io";

/** How a mount uses the storage it names: the mount profile ("" is the storage's own default) and read-only. */
export interface MountAccess {
  profile: string;
  readOnly: boolean;
}

export const defaultMountAccess: MountAccess = { profile: "", readOnly: false };

/** One mount of a role, as the Job forms edit it. */
export interface JobMount extends MountAccess {
  type: MountType;
  objectStorage: string;
  mountPath: string;
  hostPath: string;
  rawVolume?: CRDVolume;
}

/** The storages a cluster's Job can mount. Its volume names the storage; RLark resolves the StorageClass. */
export async function listMountableStorages(cluster?: string) {
  const storages = await storageClassesApi.list<{ name: string; description: string; bucket: string }>(cluster);
  return Object.values(storages).map(({ name, description, bucket }) => ({ id: name, name, description, bucket }));
}

export type MountField = Exclude<keyof JobMount, "rawVolume">;

// A storage mount names the storage; RLark resolves it to the StorageClass or
// node directory of the cluster the Task runs in.
export function storageVolume(name: string, mount: MountAccess & { objectStorage: string }) {
  return {
    name,
    csi: {
      driver: STORAGE_DRIVER,
      ...(mount.readOnly ? { readOnly: true } : {}),
      volumeAttributes: {
        storage: mount.objectStorage,
        ...(mount.profile ? { profile: mount.profile } : {}),
      },
    },
  };
}

// The form's mount for a volume that names a storage.
export function storageMount(
  csi: NonNullable<CRDVolume["csi"]>,
  mountPath: string,
) {
  return {
    type: "storage" as const,
    objectStorage: csi.volumeAttributes?.storage ?? "",
    mountPath,
    hostPath: "",
    profile: csi.volumeAttributes?.profile ?? "",
    readOnly: csi.readOnly ?? false,
  };
}

// A storage mount's profile and access, as a Job's settings list them.
export function storageMountLabel(
  mount: MountAccess,
  zh: boolean,
) {
  const t = bilingual(zh);
  const profile = mount.profile || t("默认", "default");
  return mount.readOnly ? `${profile} · ${t("只读", "read-only")}` : profile;
}
