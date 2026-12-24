// The mock console's site network: three sites, their hubs, and a discovery scan that runs on a clock.
import type { SiteDiscoveryScan } from "./siteNetworkApi";
import { conflict, json, notFound, type Route } from "./mockResponses.js";

const mockSiteNetwork = {
  resourceVersion: "mock-rv-12",
  generation: 12,
  sites: [
    {
      name: "office",
      clusters: ["rlark-local-dev-gpu"],
      discovery: {
        enabled: false,
        ranges: ["10.11.12.0/22"],
        intervalSeconds: 30,
        from: { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1" },
      },
    },
    {
      name: "lab",
      clusters: ["rlark-robot-s1u-01"],
      discovery: {
        enabled: true,
        ranges: ["192.168.31.0/24", "10.11.12.0/22"],
        intervalSeconds: 30,
        from: { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1" },
      },
    },
    { name: "ksyun", clusters: ["rlark-ksyun-gpu"] },
  ],
  members: [
    { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1", role: "Hub", site: "office", address: "10.254.240.1" },
    { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-2", role: "Hub", site: "office", address: "10.254.240.6" },
    { clusterID: "rlark-robot-s1u-01", nodeName: "lab-hub", role: "Hub", site: "lab", address: "10.254.240.5" },
    { clusterID: "rlark-ksyun-gpu", nodeName: "10-0-2-57", role: "Hub", site: "ksyun", address: "10.254.240.2" },
  ],
  nodeClasses: [
    {
      name: "s1u",
      hasAccess: true,
      hasDiscovery: true,
      entryPort: 22,
      hostKeyFingerprints: ["SHA256:mock-factory-key"],
    },
  ],
  status: {
    observedGeneration: 12,
    members: 4,
    unreachable: [],
    conditions: [
      { type: "Ready", status: "True", reason: "Computed", message: "" },
      {
        type: "FullyConnected",
        status: "True",
        reason: "AllPairsReachable",
        message: "",
      },
    ],
  },
};

type MockSite = (typeof mockSiteNetwork.sites)[number];

const mockDiscoveryScans = new Map<string, SiteDiscoveryScan>();

const scanAnswer = (scan: SiteDiscoveryScan) => json(scan, scan.phase === "Running" ? 202 : 200);

// A scan ends by itself 2.5 seconds after it began.
function currentScan(siteName: string) {
  const scan = mockDiscoveryScans.get(siteName);
  if (scan?.phase === "Running" && Date.now() - Date.parse(scan.startedAt) > 2500) {
    scan.phase = "Succeeded";
    scan.completed = scan.total;
  }
  return scan;
}

async function startScan(site: MockSite, request: Request) {
  const { id } = await request.json();
  const current = currentScan(site.name);
  if (current && (current.id === id || current.phase === "Running")) return scanAnswer(current);
  if (!site.discovery?.enabled) return conflict("Save scan settings first.");
  const total = mockSiteNetwork.members.filter((member) => member.site === site.name && member.role === "Hub").length;
  const scan: SiteDiscoveryScan = { id, startedAt: new Date().toISOString(), phase: "Running", total, completed: 0, failed: 0 };
  mockDiscoveryScans.set(site.name, scan);
  return scanAnswer(scan);
}

async function saveDiscovery(site: MockSite, request: Request) {
  const body = await request.json();
  if (body.resourceVersion !== mockSiteNetwork.resourceVersion) return conflict("The site network changed meanwhile.");
  site.discovery = body.discovery;
  mockSiteNetwork.generation += 1;
  mockSiteNetwork.resourceVersion = `mock-rv-${mockSiteNetwork.generation}`;
  mockSiteNetwork.status.observedGeneration = mockSiteNetwork.generation;
  return json(mockSiteNetwork);
}

export const siteNetworkRoute: Route = async (method, path, request) => {
  if (method === "GET" && path === "/api/v1/station/site-network") return json(mockSiteNetwork);
  const route = path.match(/^\/api\/v1\/station\/site-network\/sites\/([^/]+)\/(scan|discovery)$/);
  if (!route) return;
  const site = mockSiteNetwork.sites.find((item) => item.name === decodeURIComponent(route[1]));
  if (!site) return notFound("site not found");
  switch (`${method} ${route[2]}`) {
    case "GET scan":
      return json(currentScan(site.name) ?? null);
    case "POST scan":
      return startScan(site, request);
    case "PUT discovery":
      return saveDiscovery(site, request);
  }
};
