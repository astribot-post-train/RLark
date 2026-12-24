import { useCallback, useEffect, useState } from "react";
import { siteNetworkApi, type SiteNetworkSpec } from "../siteNetworkApi";
import { bilingual } from "../i18n";
import { clusterNodeKey } from "../lib/stationKeys";
import { useAction } from "./useAction";

type SiteNetworkNode = SiteNetworkSpec["nodes"][number];
const publicEndpoint = (node: SiteNetworkNode) => node.endpoints?.find((endpoint) => endpoint.scope === "Public");

// The hubs the Internet reaches, and which of them carry the traffic of machines that join by a public code: one is
// enough, and without one no public code can be given out.
export function PublicRelays({ zh, disabled }: { zh: boolean; disabled: boolean }) {
  const t = bilingual(zh);
  const [spec, setSpec] = useState<SiteNetworkSpec>();
  const { pending, error, run } = useAction();
  const load = useCallback(() => siteNetworkApi.spec().then(setSpec), []);
  useEffect(() => {
    if (!disabled) void run(load);
  }, [disabled, load]); // eslint-disable-line react-hooks/exhaustive-deps
  const hubs = spec?.nodes.filter(publicEndpoint) ?? [];
  // The controller's status writes move the resourceVersion too, so the switch is set on what is there now.
  const setRelay = (hub: SiteNetworkNode, relay: boolean) =>
    void run(async () => {
      const { resourceVersion, nodes: current } = await siteNetworkApi.spec();
      const nodes = current.map((node) =>
        node.clusterID === hub.clusterID && node.nodeName === hub.nodeName ? { ...node, relay } : node,
      );
      setSpec(await siteNetworkApi.updateSpec({ resourceVersion, nodes }));
    });

  return (
    <section className="site-network-context">
      <h4 className="site-network-group-title">{t("公网枢纽的转发", "Relaying at public hubs")}</h4>
      <p className="site-network-group-desc">
        {t(
          "只能上公网的机器用入网码加入时，由勾上的枢纽转发到管理面；至少要有一个。",
          "Machines on the Internet that join by a code reach the management plane through a ticked hub; one is needed.",
        )}
      </p>
      {error && <div className="site-network-error" role="alert">{error}</div>}
      {hubs.map((hub) => (
        <label key={clusterNodeKey(hub.clusterID, hub.nodeName)} className="site-network-switch">
          <input
            type="checkbox"
            checked={Boolean(hub.relay)}
            disabled={disabled || pending}
            onChange={(event) => setRelay(hub, event.target.checked)}
          />
          <span className="site-network-switch-track" aria-hidden="true" />
          <span>
            <strong>{hub.nodeName}</strong>
            <small>{hub.clusterID} · {publicEndpoint(hub)?.address}</small>
          </span>
        </label>
      ))}
    </section>
  );
}
