import type {
  SiteNetworkDiscovery,
  SiteNetworkSite,
  SiteNetworkView,
} from "../api.js";

export function siteDisplay(
  site: SiteNetworkSite,
  displayNames: Record<string, string>,
) {
  const clusterNames = site.clusters.map(
    (id) => displayNames[id]?.trim() || id,
  );
  return {
    title: clusterNames.length === 1 ? clusterNames[0] : site.name,
    clusterNames,
  };
}

// The ports of the comma-separated field; anything that is no whole number becomes 0, which validateDiscovery refuses.
export function parseSSHPorts(text: string) {
  return text
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean)
    .map((item) => (Number.isInteger(Number(item)) ? Number(item) : 0));
}

export function validateDiscovery(
  discovery: SiteNetworkDiscovery,
  zh: boolean,
) {
  const ranges = discovery.ranges.map((range) => range.trim()).filter(Boolean);
  if (ranges.length < 1 || ranges.length > 8)
    return zh ? "网段数量必须为 1 到 8 条。" : "Enter between 1 and 8 ranges.";
  const networks = new Set<string>();
  for (const range of ranges) {
    const match = range.match(
      /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/,
    );
    if (
      !match ||
      match.slice(1, 5).some((octet) => Number(octet) > 255) ||
      Number(match[5]) < 22 ||
      Number(match[5]) > 32
    ) {
      return zh
        ? `${range} 不是有效的 IPv4 /22 或更小网段。`
        : `${range} must be a valid IPv4 prefix of /22 or smaller.`;
    }
    const [a, b, c, d, bits] = match.slice(1).map(Number);
    networks.add(`${Math.floor((((a * 256 + b) * 256 + c) * 256 + d) / 2 ** (32 - bits))}/${bits}`);
  }
  if (networks.size !== ranges.length)
    return zh ? "网段不能重复。" : "Ranges must be unique.";
  if (!discovery.from.clusterID || !discovery.from.nodeName)
    return zh ? "请选择管理面拨号 Hub。" : "Select a management-plane Hub.";
  const ports = discovery.sshPorts ?? [];
  if (
    ports.length > 4 ||
    ports.some((port) => !Number.isInteger(port) || port < 1 || port > 65535) ||
    new Set(ports).size !== ports.length
  ) {
    return zh
      ? "SSH 端口必须是 1–65535 的不重复整数，最多 4 个。"
      : "SSH ports must be unique integers from 1 to 65535, with at most 4 ports.";
  }
  return "";
}

// The site whose SiteNetwork entry lists the cluster; "" when no site lists it.
// Discovery is reported per site, so a cluster's machines are that site's.
export function siteOfCluster(
  view: SiteNetworkView | undefined,
  clusterID: string,
) {
  if (!clusterID) return "";
  return (
    view?.sites.find((site) => site.clusters.includes(clusterID))?.name ?? ""
  );
}
