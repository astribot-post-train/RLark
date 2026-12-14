import { Database, HardDrive, Link2 } from "lucide-react";
import type { Copy } from "../../i18n";
import { storageCopy } from "../i18n";
import { smbLocation, storageLocation, storageProviderLabel } from "../lib/smbStorage";
import { storageVolumeExample, type StorageClass } from "../lib/storageClass";

type DetailRow = [label: string, value: string | undefined, multiline?: boolean];

function storageBadgeLabel(
  storageClass: StorageClass,
  s: ReturnType<typeof storageCopy>,
): string {
  if (storageClass.type === "hostpath") return s.typeHostPath;
  if (storageClass.type === "smb") return "SMB / NAS";
  return storageClass.pathStyle ? s.pathStyleEnabled : s.standardAccess;
}

function storageDetails(storage: StorageClass, s: ReturnType<typeof storageCopy>) {
  const basic: DetailRow[] = [[s.provider, storageProviderLabel(storage)]];
  const connection: DetailRow[] = [];
  switch (storage.type) {
    case "hostpath":
      basic.push([s.hostPath, storage.path || "—"], [s.fsType, storage.fs_type || "—"]);
      connection.push([s.clusters, storage.clusters.join(", ") || "—"]);
      break;
    case "smb":
      basic.push([s.share, smbLocation(storage)], [s.username, storage.username || "—"]);
      connection.push([s.host, storage.host || "—"], [s.domain, storage.domain || "—"]);
      break;
    case "s3": {
      basic.push([s.bucket, storage.bucket], [s.region, storage.region || "—"]);
      connection.push(
        [s.endpoint, storage.endpoint || "—"],
        [s.mountEndpoint, storage.mount_endpoint || storage.endpoint || "—"],
      );
      const endpoints = Object.entries(storage.cluster_mount_endpoints ?? {});
      if (endpoints.length) {
        connection.push([
          s.clusterEndpoints,
          endpoints.map(([id, url]) => `${id}: ${url}`).join("\n"),
          true,
        ]);
      }
      const options = [
        ...(storage.effective_mount_options ?? []),
        ...Object.entries(storage.effective_backend_options ?? {}).map(
          ([key, value]) => `${key}=${value}`,
        ),
      ];
      connection.push(
        [s.pathStyle, storage.pathStyle ? s.enabled : s.disabled],
        [s.prefix, storage.prefix || "—"],
        [s.vfsCacheMode, storage.vfs_cache_mode],
        [s.mountProfile, storage.mount_profile],
        [s.effectiveOptions, options.join("\n"), true],
      );
      break;
    }
  }
  basic.push([s.createdAt, storage.createdAt || "—"]);
  connection.push([s.description, storage.description || "—"]);
  const profiles = Object.entries(storage.profiles ?? {})
    .map(([name, value]) => `${name}${name === storage.default_profile ? " *" : ""}: ${value}`)
    .join("\n");
  const usage: DetailRow[] = [
    [s.profiles, profiles || (storage.type === "hostpath" ? "default, read" : "—"), true],
    ["YAML", storageVolumeExample(storage.name), true],
  ];
  return [
    { icon: Database, title: s.basicInfo, hint: s.basicInfoHint, rows: basic },
    { icon: Link2, title: s.connection, hint: s.connectionHint, rows: connection },
    { icon: HardDrive, title: s.usage, hint: s.usageHint, rows: usage },
  ];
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
  return (
    <div className="page-content resource-page storage-detail-page">
      <div className="section-heading storage-detail-hero">
        <div>
          <button type="button" className="plain-button back-button" onClick={onBack}>
            ← {s.backToStorage}
          </button>
          <span className="eyebrow">
            <HardDrive size={13} />
            {s.eyebrow}
          </span>
          <h2>{storageClass.name}</h2>
          <p>
            {storageProviderLabel(storageClass)} · {storageLocation(storageClass)}
          </p>
          <div className="storage-detail-badges">
            <span>{storageClass.namespace}</span>
            <span>{storageBadgeLabel(storageClass, s)}</span>
          </div>
        </div>
      </div>
      <div className="node-detail-body storage-detail-layout">
        {storageDetails(storageClass, s).map(({ icon: Icon, title, hint, rows }) => (
          <section key={title} className="node-detail-section storage-detail-panel">
            <span className="node-detail-label">
              <Icon size={15} />
              {title}
            </span>
            <p className="storage-detail-section-copy">{hint}</p>
            <div className="node-detail-grid storage-detail-info-grid">
              {rows.map(([label, value, multiline]) => (
                <div key={label}>
                  <span className="muted">{label}</span>
                  {multiline ? <pre>{value}</pre> : <strong>{value}</strong>}
                </div>
              ))}
            </div>
          </section>
        ))}
      </div>
    </div>
  );
}
