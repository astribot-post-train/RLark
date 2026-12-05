/** Layout and fallback rules for the live network topology. */

export const LIVE_NODE_FONT = 12;
export const LIVE_CLUSTER_FONT = 15;
export const LIVE_MIN_FONT = 11;
/** Fits a 1440px desktop after the admin sidebar and page padding. */
export const DESKTOP_SCENE_WIDTH = 1080;
export const MAX_CLUSTER_COLUMNS = 3;

const NODE_W = 140;
const NODE_H = 48;
const NODE_GAP_X = 12;
const NODE_GAP_Y = 12;
const CLUSTER_PAD_X = 18;
const CLUSTER_PAD_TOP = 40;
const CLUSTER_PAD_BOTTOM = 14;
const MAX_NODE_COLS = 10;
const CLUSTER_GAP = 20;
const MARGIN = 16;
const RELAY_W = 168;
const RELAY_H = 56;
const RELAY_Y = 16;
const LABEL_INSET = 28;
const SSH_LANE_NEAR = 16;
const SSH_LANE_FAR = 34;
const SSH_CLEARANCE = SSH_LANE_FAR + 14;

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
  /** SSH attachment points on the relay border. Forward and reverse use different ports. */
  ports?: Array<{ x: number; y: number }>;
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

  const top = needsRelay ? RELAY_Y + RELAY_H + SSH_CLEARANCE : MARGIN;
  let cursorX = MARGIN;
  let cursorY = top;
  let rowHeight = 0;
  let maxRight = MARGIN;
  const placed: PlacedCluster[] = [];
  const clusterMaxWidth = DESKTOP_SCENE_WIDTH - MARGIN * 2;

  for (const id of order) {
    const list = members.get(id) ?? [];
    const size = clusterSize(list.length, clusterMaxWidth);
    if (
      cursorX > MARGIN &&
      cursorX + size.width > DESKTOP_SCENE_WIDTH - MARGIN
    ) {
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
          size.nodeW - LABEL_INSET,
          LIVE_NODE_FONT,
        ),
        clusterId: id,
        x: cluster.x + CLUSTER_PAD_X + col * (size.nodeW + size.gapX),
        y: cluster.y + CLUSTER_PAD_TOP + row * (size.nodeH + size.gapY),
        width: size.nodeW,
        height: size.nodeH,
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

  const sshPaths = input.paths.filter((path) => {
    const source = placedNodes.get(path.sourceUid);
    const destination = placedNodes.get(path.destinationUid);
    return (
      source &&
      destination &&
      linkKind(source.clusterId, destination.clusterId) === "ssh"
    );
  });
  const pairOrder: string[] = [];
  const pairIndex = new Map<string, number>();
  for (const path of sshPaths) {
    const key = [path.sourceUid, path.destinationUid].sort().join("\0");
    if (pairIndex.has(key)) continue;
    pairIndex.set(key, pairOrder.length);
    pairOrder.push(key);
  }

  const edges: PlacedEdge[] = [];
  for (const path of input.paths) {
    const source = placedNodes.get(path.sourceUid);
    const destination = placedNodes.get(path.destinationUid);
    if (!source || !destination) continue;
    const kind = linkKind(source.clusterId, destination.clusterId);
    const sign = path.sourceUid <= path.destinationUid ? 1 : -1;
    const pairKey = [path.sourceUid, path.destinationUid].sort().join("\0");
    const routed =
      kind === "ssh" && relay
        ? sshPath(
            source,
            destination,
            relay,
            sign,
            pairIndex.get(pairKey) ?? 0,
            pairOrder.length,
          )
        : { d: tcpPath(source, destination, sign), ports: undefined };
    edges.push({
      pathId: path.pathId,
      kind,
      d: routed.d,
      sourceUid: path.sourceUid,
      destinationUid: path.destinationUid,
      motion: businessMotion(path.business, options.showBusiness),
      ports: routed.ports,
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
  agentNamespaceConflict?: boolean;
  phase?: string;
}

export interface RegistryNodeInput {
  uid?: string;
  name: string;
  namespace?: string;
  agentConnected?: string;
}

export interface ManagementNode {
  uid: string;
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
  const claims = new Map<string, number>();
  for (const cluster of clusters) {
    if (cluster.agentNamespace) {
      claims.set(
        cluster.agentNamespace,
        (claims.get(cluster.agentNamespace) ?? 0) + 1,
      );
    }
  }
  const owners = new Map<string, ManagementGroup>();
  for (const cluster of clusters) {
    if (!cluster.id || byId.has(cluster.id) || cluster.phase === "Delisted")
      continue;
    const group: ManagementGroup = {
      id: cluster.id,
      name: cluster.name || cluster.id,
      registered: true,
      nodes: [],
    };
    byId.set(cluster.id, group);
    groups.push(group);
    const namespace = cluster.agentNamespace;
    if (
      namespace &&
      claims.get(namespace) === 1 &&
      !cluster.agentNamespaceConflict
    ) {
      owners.set(namespace, group);
    }
  }

  const unmatched = new Map<string, ManagementGroup>();
  for (const node of nodes) {
    const name = node.name.trim();
    if (!name) continue;
    const namespace = (node.namespace ?? "").trim();
    const item: ManagementNode = {
      uid: node.uid ?? "",
      name,
      namespace,
      agent: agentState(node.agentConnected),
    };
    const group = owners.get(namespace);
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

/** Widens a registry card so a long, common node name stays whole on screen. */
function registryNodeWidth(nodes: readonly ManagementNode[]): number {
  let widest = 0;
  for (const node of nodes) {
    widest = Math.max(widest, textWidth(node.name, LIVE_NODE_FONT));
  }
  return Math.ceil((widest + LABEL_INSET) / 4) * 4;
}

export function layoutRegistry(inventory: ManagementInventory): RegistryScene {
  const clusterMaxWidth = DESKTOP_SCENE_WIDTH - MARGIN * 2;
  const sized = inventory.groups.map((group) => ({
    group,
    size: clusterSize(
      group.nodes.length,
      clusterMaxWidth,
      registryNodeWidth(group.nodes),
    ),
  }));
  const rows: Array<typeof sized> = [];
  let row: typeof sized = [];
  let rowWidth = 0;
  for (const item of sized) {
    const next =
      row.length === 0
        ? item.size.width
        : rowWidth + CLUSTER_GAP + item.size.width;
    if (
      row.length > 0 &&
      (row.length >= MAX_CLUSTER_COLUMNS ||
        next + MARGIN * 2 > DESKTOP_SCENE_WIDTH)
    ) {
      rows.push(row);
      row = [item];
      rowWidth = item.size.width;
      continue;
    }
    row.push(item);
    rowWidth = next;
  }
  if (row.length > 0) rows.push(row);

  const rowWidths = rows.map(
    (items) =>
      items.reduce((sum, item) => sum + item.size.width, 0) +
      CLUSTER_GAP * Math.max(0, items.length - 1),
  );
  const packedWidth = rowWidths.reduce(
    (max, value) => Math.max(max, value + MARGIN * 2),
    0,
  );
  const width = Math.max(packedWidth, RELAY_W + MARGIN * 2, 320);
  const hub = {
    x: Math.round((width - RELAY_W) / 2),
    y: MARGIN,
    width: RELAY_W,
    height: 48,
  };
  let cursorY = hub.y + hub.height + 40;
  const groups: RegistryScene["groups"] = [];
  const rowIndex = new Map<string, number>();

  rows.forEach((items, index) => {
    let cursorX = Math.round((width - rowWidths[index]) / 2);
    let rowHeight = 0;
    for (const item of items) {
      const placed: RegistryScene["groups"][number] = {
        id: item.group.id,
        name: item.group.name,
        label: fitLabel(
          item.group.name || item.group.id,
          item.size.width - LABEL_INSET,
          LIVE_CLUSTER_FONT,
        ),
        registered: item.group.registered,
        x: cursorX,
        y: cursorY,
        width: item.size.width,
        height: item.size.height,
        nodes: [],
        agents: [],
      };
      item.group.nodes.forEach((node, nodeIndex) => {
        const col = nodeIndex % item.size.cols;
        const nodeRow = Math.floor(nodeIndex / item.size.cols);
        placed.nodes.push({
          uid: node.uid,
          name: node.name,
          label: fitLabel(
            node.name,
            item.size.nodeW - LABEL_INSET,
            LIVE_NODE_FONT,
          ),
          clusterId: item.group.id,
          x:
            placed.x + CLUSTER_PAD_X + col * (item.size.nodeW + item.size.gapX),
          y:
            placed.y +
            CLUSTER_PAD_TOP +
            nodeRow * (item.size.nodeH + item.size.gapY),
          width: item.size.nodeW,
          height: item.size.nodeH,
        });
        placed.agents.push(node.agent);
      });
      groups.push(placed);
      rowIndex.set(placed.id, index);
      rowHeight = Math.max(rowHeight, item.size.height);
      cursorX += item.size.width + CLUSTER_GAP;
    }
    cursorY += rowHeight + CLUSTER_GAP;
  });

  const height = Math.max(cursorY - CLUSTER_GAP + MARGIN, 180);
  const leftChannel = 12;
  const rightChannel = width - 12;
  let lowerOrdinal = 0;
  const wires = groups.map((group) => {
    const index = rowIndex.get(group.id) ?? 0;
    const channel =
      index === 0
        ? leftChannel
        : lowerOrdinal++ % 2 === 0
          ? leftChannel
          : rightChannel;
    return {
      groupId: group.id,
      d: managementWire(hub, group, index, channel),
    };
  });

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

function nonzero(value: number | null | undefined): boolean {
  return typeof value === "number" && Number.isFinite(value) && value !== 0;
}

function nodeMetrics(count: number): {
  nodeW: number;
  nodeH: number;
  gapX: number;
  gapY: number;
  preferCols: number;
} {
  if (count >= 80) {
    return { nodeW: 92, nodeH: 30, gapX: 8, gapY: 6, preferCols: 10 };
  }
  if (count >= 16) {
    return { nodeW: 104, nodeH: 32, gapX: 8, gapY: 8, preferCols: 9 };
  }
  return {
    nodeW: NODE_W,
    nodeH: NODE_H,
    gapX: NODE_GAP_X,
    gapY: NODE_GAP_Y,
    preferCols: 4,
  };
}

function clusterSize(
  count: number,
  maxWidth: number,
  minNodeW = 0,
): {
  cols: number;
  rows: number;
  width: number;
  height: number;
  nodeW: number;
  nodeH: number;
  gapX: number;
  gapY: number;
} {
  if (count <= 0) {
    return {
      cols: 1,
      rows: 0,
      width: 200,
      height: 72,
      nodeW: NODE_W,
      nodeH: NODE_H,
      gapX: NODE_GAP_X,
      gapY: NODE_GAP_Y,
    };
  }
  const metrics = nodeMetrics(count);
  let nodeW = Math.max(
    metrics.nodeW,
    Math.min(minNodeW, maxWidth - CLUSTER_PAD_X * 2),
  );
  let cols = Math.min(metrics.preferCols, MAX_NODE_COLS, count);
  const widthFor = (columns: number, card: number) =>
    CLUSTER_PAD_X * 2 + columns * card + (columns - 1) * metrics.gapX;
  while (cols > 1 && widthFor(cols, nodeW) > maxWidth) cols -= 1;
  while (widthFor(cols, nodeW) > maxWidth && nodeW > metrics.nodeW) nodeW -= 4;
  while (widthFor(cols, nodeW) > maxWidth && nodeW > 72) nodeW -= 4;
  const rows = Math.ceil(count / cols);
  return {
    cols,
    rows,
    width: widthFor(cols, nodeW),
    height:
      CLUSTER_PAD_TOP +
      CLUSTER_PAD_BOTTOM +
      rows * metrics.nodeH +
      Math.max(0, rows - 1) * metrics.gapY,
    nodeW,
    nodeH: metrics.nodeH,
    gapX: metrics.gapX,
    gapY: metrics.gapY,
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

function edgePort(from: Rect, toward: Rect, sign: number): Point {
  const point = anchor(from, toward);
  const shift = sign * 12;
  const cx = from.x + from.width / 2;
  const cy = from.y + from.height / 2;
  const tx = toward.x + toward.width / 2;
  const ty = toward.y + toward.height / 2;
  if (Math.abs(tx - cx) >= Math.abs(ty - cy)) {
    return {
      x: point.x,
      y: clamp(point.y + shift, from.y + 8, from.y + from.height - 8),
    };
  }
  return {
    x: clamp(point.x + shift, from.x + 8, from.x + from.width - 8),
    y: point.y,
  };
}

function tcpPath(source: Rect, destination: Rect, sign: number): string {
  if (sameRect(source, destination)) return loopPath(source);
  const start = edgePort(source, destination, sign);
  const end = edgePort(destination, source, sign);
  const dx = end.x - start.x;
  const dy = end.y - start.y;
  const length = Math.hypot(dx, dy) || 1;
  const track = 36;
  const ox = Math.round((-dy / length) * track * sign);
  const oy = Math.round((dx / length) * track * sign);
  const mx = Math.round((start.x + end.x) / 2) + ox;
  const my = Math.round((start.y + end.y) / 2) + oy;
  return `M ${start.x} ${start.y} Q ${mx} ${my} ${end.x} ${end.y}`;
}

function sshPath(
  source: Rect,
  destination: Rect,
  relay: Rect,
  sign: number,
  slot: number,
  slotCount: number,
): { d: string; ports: Array<{ x: number; y: number }> } {
  const laneY = Math.round(
    relay.y + relay.height + (sign > 0 ? SSH_LANE_NEAR : SSH_LANE_FAR),
  );
  const inset = 18;
  const usable = Math.max(relay.width - inset * 2, 8);
  const t = slotCount <= 1 ? 0.5 : (slot + 0.5) / slotCount;
  const center = relay.x + inset + usable * t;
  const spread = 12;
  const portInX = clamp(
    Math.round(center - sign * spread),
    relay.x + 8,
    relay.x + relay.width - 8,
  );
  const portOutX = clamp(
    Math.round(center + sign * spread),
    relay.x + 8,
    relay.x + relay.width - 8,
  );
  const portY = Math.round(relay.y + relay.height);
  const start = edgePort(
    source,
    { x: portInX, y: laneY, width: 0, height: 0 },
    sign,
  );
  const end = edgePort(
    destination,
    { x: portOutX, y: laneY, width: 0, height: 0 },
    sign,
  );
  const ports = [
    { x: portInX, y: portY },
    { x: portOutX, y: portY },
  ];
  const d = [
    `M ${start.x} ${start.y}`,
    `L ${start.x} ${laneY}`,
    `L ${portInX} ${laneY}`,
    `L ${portInX} ${portY}`,
    `L ${portOutX} ${portY}`,
    `L ${portOutX} ${laneY}`,
    `L ${end.x} ${laneY}`,
    `L ${end.x} ${end.y}`,
  ].join(" ");
  return { d, ports };
}

function managementWire(
  hub: Rect,
  group: Rect,
  rowIndex: number,
  channelX: number,
): string {
  const topX = Math.round(group.x + group.width / 2);
  const topY = Math.round(group.y);
  const portY = Math.round(hub.y + hub.height);
  if (rowIndex === 0) {
    const portX = clamp(topX, hub.x + 10, hub.x + hub.width - 10);
    return `M ${portX} ${portY} L ${topX} ${topY}`;
  }
  const gapY = Math.round(group.y - CLUSTER_GAP / 2);
  const portX = channelX < hub.x + hub.width / 2 ? hub.x : hub.x + hub.width;
  return `M ${portX} ${portY} L ${Math.round(channelX)} ${portY} L ${Math.round(channelX)} ${gapY} L ${topX} ${gapY} L ${topX} ${topY}`;
}

function clamp(value: number, min: number, max: number): number {
  return Math.round(Math.min(max, Math.max(min, value)));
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
