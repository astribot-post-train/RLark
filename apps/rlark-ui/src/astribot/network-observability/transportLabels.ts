import type { ZhEn } from "../i18n";
import type { NetworkTransport } from "./api";

export const transportLabels: Record<NetworkTransport, ZhEn> = {
  ssh_relay: ["SSH 中继", "SSH Relay"],
  direct_tcp: ["TCP 直连", "Direct TCP"],
};
