import { Network, Server } from "lucide-react";

export function NodeIcon({ relay, size }: { relay: boolean; size: number }) {
  const Icon = relay ? Network : Server;
  return <Icon size={size} aria-hidden="true" />;
}
