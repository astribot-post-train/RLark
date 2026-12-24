import { useId } from "react";
import { bilingual } from "../../i18n";
import { stationLinkStatuses } from "./linkText";
import type { StationLinkRow } from "./stationMap";

/** How many links are in each state, as a ring and a list. */
export function StationLinkHealth({
  links,
  zh,
}: {
  links: StationLinkRow[];
  zh: boolean;
}) {
  const t = bilingual(zh);
  const id = useId();
  if (!links.length) return null;
  const counts = Object.entries(stationLinkStatuses).map(([tone, status]) => ({
    tone,
    label: t(...status),
    count: links.filter(({ edge }) => edge.tone === tone).length,
  }));
  let start = 0;
  const slices = counts.flatMap(({ tone, count }) => {
    if (!count) return [];
    const end = start + (count / links.length) * 100;
    const slice = `var(--station-map-${tone}) ${start}% ${end}%`;
    start = end;
    return [slice];
  });
  return (
    <section className="station-link-health" aria-labelledby={id}>
      <h3 id={id}>{t("链路状态分布", "Link status breakdown")}</h3>
      <div className="station-link-health-body">
        <div
          className="station-link-donut"
          style={{ background: `conic-gradient(${slices.join(",")})` }}
        >
          <div>
            <strong>{links.length}</strong>
            <small>{t("链路组", "Link groups")}</small>
          </div>
        </div>
        <ul>
          {counts.map(({ tone, label, count }) => (
            <li key={tone} data-tone={tone}>
              <span>{label}</span>
              <strong>{count}</strong>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}
