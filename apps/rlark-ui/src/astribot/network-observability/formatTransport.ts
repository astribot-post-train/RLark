import type { NetworkTransport } from "../../api";

export function formatTransport(
  transport: NetworkTransport,
  zh: boolean,
): string {
  if (transport === "ssh_relay") return zh ? "SSH 中继" : "SSH Relay";
  return zh ? "TCP 直连" : "Direct TCP";
}
