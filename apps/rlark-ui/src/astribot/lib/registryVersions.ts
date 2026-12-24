import type { RegistryTagDetail } from "../registryApi";

/** Tags that resolve to the same manifest digest, shown as one image version. */
export interface RegistryVersion {
  key: string;
  digest?: string;
  /** The first tag is the main tag; the rest are aliases. */
  tags: string[];
  created?: string;
  size?: number;
  platforms: string[];
  unavailable: boolean;
}

const timestampedTag = /^\d{8}-\d{4}-/;

// The main tag is the first timestamped one, else the longest.
function mainTagFirst(tags: string[]): string[] {
  const main =
    tags.find((tag) => timestampedTag.test(tag)) ??
    tags.reduce((longest, tag) => (tag.length > longest.length ? tag : longest));
  return [main, ...tags.filter((tag) => tag !== main)];
}

function createdTime(version: RegistryVersion): number {
  const value = version.created ? Date.parse(version.created) : NaN;
  return Number.isNaN(value) ? -Infinity : value;
}

// An unreadable tag is a version of its own, whatever digest it reports.
function versionOf(detail: RegistryTagDetail): RegistryVersion {
  const { tag, digest, created, size } = detail;
  if (detail.error) return { key: `tag:${tag}`, digest, tags: [tag], platforms: [], unavailable: true };
  return { key: digest!, digest, tags: [tag], created, size, platforms: detail.platforms ?? [], unavailable: false };
}

// Newest first, unknown times last; at the same time a timestamped tag goes before others.
function byNewest(a: RegistryVersion, b: RegistryVersion): number {
  const timestamped = (version: RegistryVersion) => Number(timestampedTag.test(version.tags[0]));
  return createdTime(b) - createdTime(a) || timestamped(b) - timestamped(a) || b.tags[0].localeCompare(a.tags[0]);
}

/** Groups tag details by digest and sorts versions newest first; unknown times go last. */
export function groupRegistryVersions(details: RegistryTagDetail[]): RegistryVersion[] {
  const versions = new Map<string, RegistryVersion>();
  for (const detail of details) {
    const version = versionOf(detail);
    const known = versions.get(version.key);
    if (known) known.tags.push(detail.tag);
    else versions.set(version.key, version);
  }
  return [...versions.values()].map((version) => ({ ...version, tags: mainTagFirst(version.tags) })).sort(byNewest);
}

export function splitRepository(name: string): {
  namespace: string;
  short: string;
} {
  const index = name.indexOf("/");
  return index < 0
    ? { namespace: "", short: name }
    : { namespace: name.slice(0, index), short: name.slice(index + 1) };
}

export function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GB`;
}

export function isRecent(value: string | undefined, now: number): boolean {
  const time = value ? Date.parse(value) : NaN;
  return !Number.isNaN(time) && now - time >= 0 && now - time < 86400000;
}
