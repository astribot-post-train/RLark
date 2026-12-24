import type { CRDNode } from "../../types";
import { nodePrimaryAddress, type AddressedNode } from "./nodeNetwork.js";

// The S1U's vendor page, proxied by the console's nginx at the robot's node address, because the page's script dials
// a fixed address only the robot's own network reaches. undefined for other nodes.
export function vendorPageURL(node: { metadata: Pick<CRDNode["metadata"], "labels"> } & AddressedNode): string | undefined {
  const address = nodePrimaryAddress(node);
  return node.metadata.labels?.["rlark.io/robot-model"] === "s1u" && address
    ? `http://${window.location.hostname}:5141/${address}/`
    : undefined;
}
