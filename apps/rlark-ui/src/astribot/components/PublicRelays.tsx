import { useCallback, useEffect, useState } from "react";
import { siteNetworkApi, type SiteNetworkSpec } from "../api";
import { bilingual } from "../i18n";
import { useAction } from "./useAction";

// The hubs the Internet reaches, and which of them carry the traffic of machines that join by a public code: one is
// enough, and without one no public code can be given out.
export function PublicRelays({
  zh,
  disabled,
}: {
  zh: boolean;
  disabled: boolean;
}) {
  const t = bilingual(zh);
  const [spec, setSpec] = useState<SiteNetworkSpec>();
  const { pending, error, run } = useAction();
  const load = useCallback(() => siteNetworkApi.spec().then(setSpec), []);
  useEffect(() => {
    if (!disabled) void run(load);
  }, [disabled, load]); // eslint-disable-line react-hooks/exhaustive-deps
  const hubs = (spec?.nodes ?? []).filter((node) =>
    node.endpoints?.some((endpoint) => endpoint.scope === "Public"),
  );
  const toggle = (clusterID: string, nodeName: string, relay: boolean) =>
    void run(async () => {
      const nodes = spec!.nodes.map((node) =>
        node.clusterID === clusterID && node.nodeName === nodeName
          ? { ...node, relay }
          : node,
      );
      setSpec(
        await siteNetworkApi.updateSpec({
          resourceVersion: spec!.resourceVersion,
          nodes,
        }),
      );
    });

  return (
    <section className="site-network-context">
      <h4 className="site-network-group-title">
        {t("公网枢纽的转发", "Relaying at public hubs")}
      </h4>
      <p className="site-network-group-desc">
        {t(
          "只能上公网的机器用入网码加入时，由勾上的枢纽转发到管理面；至少要有一个。",
          "Machines on the Internet that join by a code reach the management plane through a ticked hub; one is needed.",
        )}
      </p>
      {error && (
        <div className="site-network-error" role="alert">
          {error}
        </div>
      )}
      {hubs.map((hub) => (
        <label
          key={`${hub.clusterID}/${hub.nodeName}`}
          className="site-network-switch"
        >
          <input
            type="checkbox"
            checked={Boolean(hub.relay)}
            disabled={disabled || pending}
            onChange={(event) =>
              toggle(hub.clusterID, hub.nodeName, event.target.checked)
            }
          />
          <span className="site-network-switch-track" aria-hidden="true" />
          <span>
            <strong>{hub.nodeName}</strong>
            <small>
              {hub.clusterID} ·{" "}
              {
                hub.endpoints?.find((endpoint) => endpoint.scope === "Public")
                  ?.address
              }
            </small>
          </span>
        </label>
      ))}
    </section>
  );
}
