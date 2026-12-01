/** Layout and fallback rules for the live network topology. */

export const LIVE_NODE_FONT = 12;
export const LIVE_CLUSTER_FONT = 15;
export const LIVE_MIN_FONT = 11;

const NODE_W = 148;
const NODE_H = 52;
const NODE_GAP_X = 16;
const NODE_GAP_Y = 14;
const CLUSTER_PAD_X = 18;
const CLUSTER_PAD_TOP = 52;
const CLUSTER_PAD_BOTTOM = 18;
const MAX_NODE_COLS = 6;
const CLUSTER_GAP = 28;
const MARGIN = 24;
const ROW_LIMIT = 1680;
const RELAY_W = 168;
const RELAY_H = 56;
const RELAY_Y = 16;
const LABEL_INSET = 28;

export const NODE_LABEL_WIDTH = NODE_W - LABEL_INSET;

export type LinkKind = "tcp" | "ssh";

export interface LiveCluster {
  id: string;
  name: string;
}

export interface LiveNode {
  uid: string;
  name: string;
  clusterId: string;
}

export interface LiveBusiness {
  state?: string;
  upBps?: number | null;
  downBps?: number | null;
}

export interface LivePath {
  pathId: string;
  sourceUid: string;
  destinationUid: string;
  sourceClusterId: string;
  destinationClusterId: string;
  transport: string;
  business?: LiveBusiness | null;
}

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface PlacedNode extends Rect {
  uid: string;
  name: string;
  label: string;
  clusterId: string;
}

export interface PlacedCluster extends Rect {
  id: string;
  name: string;
  label: string;
  nodes: PlacedNode[];
}

export interface PlacedEdge {
  pathId: string;
  kind: LinkKind;
  d: string;
  sourceUid: string;
  destinationUid: string;
  motion: boolean;
}

export interface LiveScene {
  width: number;
  height: number;
  labelFont: number;
  clusterFont: number;
  clusters: PlacedCluster[];
  relay: Rect | null;
  edges: PlacedEdge[];
}

export function shouldShowRegistryFallback(input: {
  disabled: boolean;
  errorStatus: number | null;
}): boolean {
  if (input.errorStatus === 401 || input.errorStatus === 403) return false;
  return input.disabled;
}

export function businessMotion(
  business: LiveBusiness | null | undefined,
  overlayEnabled: boolean,
): boolean {
  if (!overlayEnabled || !business || business.state !== "fresh") return false;
  return nonzero(business.upBps) || nonzero(business.downBps);
}

export function linkKind(
  sourceClusterId: string,
  destinationClusterId: string,
): LinkKind {
  return sourceClusterId === destinationClusterId ? "tcp" : "ssh";
}

export function recordedTransportLabel(transport: string, zh: boolean): string {
  if (transport === "ssh_relay") return zh ? "SSH 中继" : "SSH Relay";
  if (transport === "direct_tcp") return zh ? "TCP 直连" : "Direct TCP";
  return transport;
}

export function findReversePath<
  T extends { pathId: string; sourceUid: string; destinationUid: string },
>(paths: readonly T[], selected: T): T | null {
  return (
    paths.find(
      (item) =>
        item.pathId !== selected.pathId &&
        item.sourceUid === selected.destinationUid &&
        item.destinationUid === selected.sourceUid,
    ) ?? null
  );
}

export function textWidth(text: string, fontSize: number): number {
  let width = 0;
  for (const char of text) {
    const code = char.codePointAt(0) ?? 0;
    width += code > 0xff ? fontSize : fontSize * 0.6;
  }
  return width;
}

export function fitLabel(
  text: string,
  maxWidth: number,
  fontSize: number,
): string {
  if (maxWidth <= 0 || fontSize < LIVE_MIN_FONT) return "";
  if (textWidth(text, fontSize) <= maxWidth) return text;
  const ellipsis = "…";
  if (textWidth(ellipsis, fontSize) > maxWidth) return "";
  const chars = [...text];
  let lo = 0;
  let hi = chars.length;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    const candidate = chars.slice(0, mid).join("") + ellipsis;
    if (textWidth(candidate, fontSize) <= maxWidth) lo = mid;
    else hi = mid - 1;
  }
  return lo === 0 ? ellipsis : chars.slice(0, lo).join("") + ellipsis;
}

export function layoutLiveTopology(
  input: {
    clusters: readonly LiveCluster[];
    nodes: readonly LiveNode[];
    paths: readonly LivePath[];
  },
  options: { showBusiness: boolean },
): LiveScene {
  const nodeByUid = new Map<string, LiveNode>();
  for (const node of input.nodes) {
    if (!node.uid || nodeByUid.has(node.uid)) continue;
    nodeByUid.set(node.uid, node);
  }

  const drawable = input.paths.filter((path) => {
    const source = nodeByUid.get(path.sourceUid);
    const destination = nodeByUid.get(path.destinationUid);
    return Boolean(source && destination);
  });
  const needsRelay = drawable.some((path) => {
    const source = nodeByUid.get(path.sourceUid)!;
    const destination = nodeByUid.get(path.destinationUid)!;
    return linkKind(source.clusterId, destination.clusterId) === "ssh";
  });

  const names = new Map<string, string>();
  const order: string[] = [];
  const seen = new Set<string>();
  for (const cluster of input.clusters) {
    if (!cluster.id || seen.has(cluster.id)) continue;
    seen.add(cluster.id);
    order.push(cluster.id);
    names.set(cluster.id, cluster.name || cluster.id);
  }
  const extras: string[] = [];
  for (const node of nodeByUid.values()) {
    const id = node.clusterId || "(unassigned)";
    if (seen.has(id)) continue;
    seen.add(id);
    extras.push(id);
  }
  extras.sort();
  for (const id of extras) {
    order.push(id);
    names.set(id, id === "(unassigned)" ? "" : id);
  }

  const members = new Map<string, LiveNode[]>();
  for (const id of order) members.set(id, []);
  for (const node of nodeByUid.values()) {
    const id = node.clusterId || "(unassigned)";
    members.get(id)?.push(node);
  }
  for (const list of members.values()) {
    list.sort(
      (left, right) =>
        left.name.localeCompare(right.name) ||
        left.uid.localeCompare(right.uid),
    );
  }

  const top = needsRelay ? RELAY_Y + RELAY_H + 20 : MARGIN;
  let cursorX = MARGIN;
  let cursorY = top;
  let rowHeight = 0;
  let maxRight = MARGIN;
  const placed: PlacedCluster[] = [];

  for (const id of order) {
    const list = members.get(id) ?? [];
    const size = clusterSize(list.length);
    if (cursorX > MARGIN && cursorX + size.width > ROW_LIMIT) {
      cursorX = MARGIN;
      cursorY += rowHeight + CLUSTER_GAP;
      rowHeight = 0;
    }
    const cluster: PlacedCluster = {
      id,
      name: names.get(id) || id,
      label: fitLabel(
        names.get(id) || id,
        size.width - LABEL_INSET,
        LIVE_CLUSTER_FONT,
      ),
      x: cursorX,
      y: cursorY,
      width: size.width,
      height: size.height,
      nodes: [],
    };
    list.forEach((node, index) => {
      const col = index % size.cols;
      const row = Math.floor(index / size.cols);
      cluster.nodes.push({
        uid: node.uid,
        name: node.name || node.uid,
        label: fitLabel(
          node.name || node.uid,
          NODE_LABEL_WIDTH,
          LIVE_NODE_FONT,
        ),
        clusterId: id,
        x: cluster.x + CLUSTER_PAD_X + col * (NODE_W + NODE_GAP_X),
        y: cluster.y + CLUSTER_PAD_TOP + row * (NODE_H + NODE_GAP_Y),
        width: NODE_W,
        height: NODE_H,
      });
    });
    placed.push(cluster);
    rowHeight = Math.max(rowHeight, size.height);
    cursorX += size.width + CLUSTER_GAP;
    maxRight = Math.max(maxRight, cursorX - CLUSTER_GAP);
  }

  const width = Math.max(
    maxRight + MARGIN,
    needsRelay ? RELAY_W + MARGIN * 2 : 0,
    320,
  );
  const height = Math.max(
    cursorY + rowHeight + MARGIN,
    needsRelay ? RELAY_Y + RELAY_H + MARGIN : 120,
  );
  const relay = needsRelay
    ? {
        x: Math.round((width - RELAY_W) / 2),
        y: RELAY_Y,
        width: RELAY_W,
        height: RELAY_H,
      }
    : null;

  const placedNodes = new Map<string, PlacedNode>();
  for (const cluster of placed) {
    for (const node of cluster.nodes) placedNodes.set(node.uid, node);
  }

  const edges: PlacedEdge[] = [];
  for (const path of input.paths) {
    const source = placedNodes.get(path.sourceUid);
    const destination = placedNodes.get(path.destinationUid);
    if (!source || !destination) continue;
    const kind = linkKind(source.clusterId, destination.clusterId);
    const sign = path.sourceUid <= path.destinationUid ? 1 : -1;
    const d =
      kind === "ssh" && relay
        ? sshPath(source, destination, relay, sign)
        : tcpPath(source, destination, sign);
    edges.push({
      pathId: path.pathId,
      kind,
      d,
      sourceUid: path.sourceUid,
      destinationUid: path.destinationUid,
      motion: businessMotion(path.business, options.showBusiness),
    });
  }

  return {
    width,
    height,
    labelFont: LIVE_NODE_FONT,
    clusterFont: LIVE_CLUSTER_FONT,
    clusters: placed,
    relay,
    edges,
  };
}

export type AgentLinkState = "connected" | "disconnected" | "unknown";

export interface RegistryClusterInput {
  id: string;
  name: string;
  agentNamespace?: string;
}

export interface RegistryNodeInput {
  name: string;
  namespace?: string;
  agentConnected?: string;
}

export interface ManagementNode {
  name: string;
  namespace: string;
  agent: AgentLinkState;
}

export interface ManagementGroup {
  id: string;
  name: string;
  registered: boolean;
  nodes: ManagementNode[];
}

export interface ManagementInventory {
  groups: ManagementGroup[];
}

export interface RegistryWire {
  groupId: string;
  d: string;
}

export interface RegistryScene {
  width: number;
  height: number;
  labelFont: number;
  clusterFont: number;
  hub: Rect;
  groups: Array<
    PlacedCluster & { registered: boolean; agents: AgentLinkState[] }
  >;
  wires: RegistryWire[];
}

export function inventoryFromRegistry(
  clusters: readonly RegistryClusterInput[],
  nodes: readonly RegistryNodeInput[],
): ManagementInventory {
  const groups: ManagementGroup[] = [];
  const byId = new Map<string, ManagementGroup>();
  for (const cluster of clusters) {
    if (!cluster.id || byId.has(cluster.id)) continue;
    const group: ManagementGroup = {
      id: cluster.id,
      name: cluster.name || cluster.id,
      registered: true,
      nodes: [],
    };
    byId.set(cluster.id, group);
    groups.push(group);
  }

  const unmatched = new Map<string, ManagementGroup>();
  for (const node of nodes) {
    const name = node.name.trim();
    if (!name) continue;
    const namespace = (node.namespace ?? "").trim();
    const item: ManagementNode = {
      name,
      namespace,
      agent: agentState(node.agentConnected),
    };
    const cluster = matchCluster(namespace, clusters);
    const group = cluster ? byId.get(cluster.id) : undefined;
    if (group) {
      group.nodes.push(item);
      continue;
    }
    const key = namespace || "(none)";
    let bucket = unmatched.get(key);
    if (!bucket) {
      bucket = {
        id: `unmatched:${key}`,
        name: namespace,
        registered: false,
        nodes: [],
      };
      unmatched.set(key, bucket);
      groups.push(bucket);
    }
    bucket.nodes.push(item);
  }

  for (const group of groups) {
    group.nodes.sort((left, right) => left.name.localeCompare(right.name));
  }
  return { groups };
}

export function layoutRegistry(inventory: ManagementInventory): RegistryScene {
  const hub = { x: MARGIN, y: MARGIN, width: RELAY_W, height: 52 };
  const top = hub.y + hub.height + 36;
  let cursorX = MARGIN;
  let cursorY = top;
  let rowHeight = 0;
  let maxRight = MARGIN;
  const groups: RegistryScene["groups"] = [];

  for (const group of inventory.groups) {
    const size = clusterSize(group.nodes.length);
    if (cursorX > MARGIN && cursorX + size.width > ROW_LIMIT) {
      cursorX = MARGIN;
      cursorY += rowHeight + CLUSTER_GAP;
      rowHeight = 0;
    }
    const placed: RegistryScene["groups"][number] = {
      id: group.id,
      name: group.name,
      label: fitLabel(
        group.name || group.id,
        size.width - LABEL_INSET,
        LIVE_CLUSTER_FONT,
      ),
      registered: group.registered,
      x: cursorX,
      y: cursorY,
      width: size.width,
      height: size.height,
      nodes: [],
      agents: [],
    };
    group.nodes.forEach((node, index) => {
      const col = index % size.cols;
      const row = Math.floor(index / size.cols);
      placed.nodes.push({
        uid: node.name,
        name: node.name,
        label: fitLabel(node.name, NODE_LABEL_WIDTH, LIVE_NODE_FONT),
        clusterId: group.id,
        x: placed.x + CLUSTER_PAD_X + col * (NODE_W + NODE_GAP_X),
        y: placed.y + CLUSTER_PAD_TOP + row * (NODE_H + NODE_GAP_Y),
        width: NODE_W,
        height: NODE_H,
      });
      placed.agents.push(node.agent);
    });
    groups.push(placed);
    rowHeight = Math.max(rowHeight, size.height);
    cursorX += size.width + CLUSTER_GAP;
    maxRight = Math.max(maxRight, cursorX - CLUSTER_GAP);
  }

  const width = Math.max(maxRight + MARGIN, hub.width + MARGIN * 2, 320);
  const height = Math.max(cursorY + rowHeight + MARGIN, 180);
  hub.x = Math.round((width - hub.width) / 2);
  const hubBottom = { x: hub.x + hub.width / 2, y: hub.y + hub.height };
  const wires = groups.map((group) => ({
    groupId: group.id,
    d: `M ${Math.round(hubBottom.x)} ${Math.round(hubBottom.y)} L ${Math.round(group.x + group.width / 2)} ${Math.round(group.y)}`,
  }));

  return {
    width,
    height,
    labelFont: LIVE_NODE_FONT,
    clusterFont: LIVE_CLUSTER_FONT,
    hub,
    groups,
    wires,
  };
}

function agentState(status: string | undefined): AgentLinkState {
  if (status === "True") return "connected";
  if (status === "False") return "disconnected";
  return "unknown";
}

function matchCluster(
  namespace: string,
  clusters: readonly RegistryClusterInput[],
): RegistryClusterInput | undefined {
  if (!namespace) return undefined;
  const byAgent = clusters.find(
    (cluster) => cluster.agentNamespace && cluster.agentNamespace === namespace,
  );
  if (byAgent) return byAgent;
  const byId = clusters.find((cluster) => cluster.id === namespace);
  if (byId) return byId;
  return clusters.find(
    (cluster) => cluster.name === namespace && cluster.name !== cluster.id,
  );
}

function nonzero(value: number | null | undefined): boolean {
  return typeof value === "number" && Number.isFinite(value) && value !== 0;
}

function clusterSize(count: number): {
  cols: number;
  rows: number;
  width: number;
  height: number;
} {
  if (count <= 0) {
    return { cols: 1, rows: 0, width: 220, height: 84 };
  }
  const cols = Math.min(MAX_NODE_COLS, count);
  const rows = Math.ceil(count / cols);
  return {
    cols,
    rows,
    width: CLUSTER_PAD_X * 2 + cols * NODE_W + (cols - 1) * NODE_GAP_X,
    height:
      CLUSTER_PAD_TOP +
      CLUSTER_PAD_BOTTOM +
      rows * NODE_H +
      (rows - 1) * NODE_GAP_Y,
  };
}

interface Point {
  x: number;
  y: number;
}

function anchor(from: Rect, toward: Rect): Point {
  const cx = from.x + from.width / 2;
  const cy = from.y + from.height / 2;
  const tx = toward.x + toward.width / 2;
  const ty = toward.y + toward.height / 2;
  const dx = tx - cx;
  const dy = ty - cy;
  if (Math.abs(dx) >= Math.abs(dy)) {
    return {
      x: Math.round(dx >= 0 ? from.x + from.width : from.x),
      y: Math.round(cy),
    };
  }
  return {
    x: Math.round(cx),
    y: Math.round(dy >= 0 ? from.y + from.height : from.y),
  };
}

function tcpPath(source: Rect, destination: Rect, sign: number): string {
  if (sameRect(source, destination)) return loopPath(source);
  const start = anchor(source, destination);
  const end = anchor(destination, source);
  const dx = end.x - start.x;
  const dy = end.y - start.y;
  const length = Math.hypot(dx, dy) || 1;
  const ox = Math.round((-dy / length) * 16 * sign);
  const oy = Math.round((dx / length) * 16 * sign);
  const mx = Math.round((start.x + end.x) / 2) + ox;
  const my = Math.round((start.y + end.y) / 2) + oy;
  return `M ${start.x} ${start.y} Q ${mx} ${my} ${end.x} ${end.y}`;
}

function sshPath(
  source: Rect,
  destination: Rect,
  relay: Rect,
  sign: number,
): string {
  const start = anchor(source, relay);
  const end = anchor(destination, relay);
  const rx = Math.round(relay.x + relay.width / 2);
  const ry = Math.round(relay.y + relay.height / 2 + sign * 8);
  return `M ${start.x} ${start.y} Q ${start.x} ${ry} ${rx} ${ry} Q ${end.x} ${ry} ${end.x} ${end.y}`;
}

function loopPath(node: Rect): string {
  const x = Math.round(node.x + node.width);
  const y = Math.round(node.y + 12);
  return `M ${x} ${y} C ${x + 36} ${y - 24} ${x + 36} ${y + 28} ${x} ${y + 16}`;
}

function sameRect(left: Rect, right: Rect): boolean {
  return (
    left.x === right.x &&
    left.y === right.y &&
    left.width === right.width &&
    left.height === right.height
  );
}
