import { bilingual } from "../i18n.js";

export function shouldShowRegistryFallback(input: {
  disabled: boolean;
  errorStatus: number | null;
}): boolean {
  if (input.errorStatus === 401 || input.errorStatus === 403) return false;
  return input.disabled;
}

export function recordedTransportLabel(transport: string, zh: boolean): string {
  const t = bilingual(zh);
  if (transport === "ssh_relay") return t("SSH 中继", "SSH Relay");
  if (transport === "direct_tcp") return t("TCP 直连", "Direct TCP");
  return transport;
}
