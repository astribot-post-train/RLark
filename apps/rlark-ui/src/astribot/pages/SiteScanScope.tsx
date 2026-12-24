import { useState } from "react";
import { Plus, Radar, Trash2 } from "lucide-react";
import type { SiteNetworkDiscovery } from "../siteNetworkApi";
import { DisclosureSummary } from "../components/DisclosureSummary";
import { bilingual } from "../i18n";
import { parseSSHPorts } from "../lib/siteNetwork";

export type UpdateDraft = (update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) => void;

function RangeRow({
  number,
  range,
  locked,
  removable,
  zh,
  onChange,
  onRemove,
}: {
  number: number;
  range: string;
  locked: boolean;
  removable: boolean;
  zh: boolean;
  onChange: (range: string) => void;
  onRemove: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="site-network-range-row">
      <input
        aria-label={t(`网段 ${number}`, `Range ${number}`)}
        value={range}
        disabled={locked}
        placeholder="192.168.31.0/24"
        onChange={(event) => onChange(event.target.value)}
      />
      <button
        type="button"
        className="icon-button"
        aria-label={t("删除网段", "Remove range")}
        disabled={locked || !removable}
        onClick={onRemove}
      >
        <Trash2 size={14} />
      </button>
    </div>
  );
}

function ScanRanges({
  ranges,
  validation,
  locked,
  zh,
  onUpdateDraft,
}: {
  ranges: string[];
  validation: string;
  locked: boolean;
  zh: boolean;
  onUpdateDraft: UpdateDraft;
}) {
  const t = bilingual(zh);
  const updateRanges = (update: (current: string[]) => string[]) =>
    onUpdateDraft((cur) => ({ ...cur, ranges: update(cur.ranges) }));
  return (
    <div className="site-network-ranges">
      {ranges.map((range, index) => (
        <RangeRow
          key={index}
          number={index + 1}
          range={range}
          locked={locked}
          removable={ranges.length > 1}
          zh={zh}
          onChange={(value) => updateRanges((cur) => cur.map((item, at) => (at === index ? value : item)))}
          onRemove={() => updateRanges((cur) => cur.filter((_, at) => at !== index))}
        />
      ))}
      <div className="site-network-range-actions">
        <button
          type="button"
          className="secondary-button"
          disabled={locked || ranges.length >= 8}
          onClick={() => updateRanges((cur) => [...cur, ""])}
        >
          <Plus size={14} />
          {t("添加网段", "Add range")}
        </button>
        <span>
          {ranges.length} / 8 {t("条 · /22 到 /32", "ranges · /22 to /32")}
        </span>
      </div>
      {validation && (
        <small className="site-network-inline-error" role="alert">
          {validation}
        </small>
      )}
    </div>
  );
}

function UnclassifiedSwitch({
  on,
  locked,
  zh,
  onUpdateDraft,
}: {
  on: boolean;
  locked: boolean;
  zh: boolean;
  onUpdateDraft: UpdateDraft;
}) {
  const t = bilingual(zh);
  return (
    <label className="site-network-switch">
      <input
        type="checkbox"
        checked={on}
        disabled={locked}
        onChange={(event) =>
          onUpdateDraft((cur) => ({ ...cur, includeUnclassified: event.target.checked }))
        }
      />
      <span className="site-network-switch-track" aria-hidden="true" />
      <span>
        <strong>{t("发现未分类 SSH 候选", "Discover unclassified SSH candidates")}</strong>
        <small>
          {t(
            "不登录、不检查机器内容；入网时再选择类型。",
            "No login or host inspection. Choose the machine type at join time.",
          )}
        </small>
      </span>
    </label>
  );
}

function PortsField({
  value,
  locked,
  zh,
  onChange,
}: {
  value: string;
  locked: boolean;
  zh: boolean;
  onChange: (text: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <label className="site-network-field">
      {t("额外 SSH 端口", "Additional SSH ports")}
      <input
        type="text"
        inputMode="numeric"
        value={value}
        disabled={locked}
        placeholder="22, 2222"
        onChange={(event) => onChange(event.target.value)}
      />
      <small>
        {t(
          "逗号分隔，最多 4 个端口；留空时扫描 22。",
          "Comma-separated, up to 4 ports. Empty uses port 22.",
        )}
      </small>
    </label>
  );
}

export function UnclassifiedCandidates({
  draft,
  open,
  locked,
  zh,
  onToggle,
  onUpdateDraft,
}: {
  draft: SiteNetworkDiscovery;
  open: boolean;
  locked: boolean;
  zh: boolean;
  onToggle: (open: boolean) => void;
  onUpdateDraft: UpdateDraft;
}) {
  const t = bilingual(zh);
  // What was typed is shown while it still says the draft's ports; another site or a discard shows the draft's.
  const [typedPorts, setTypedPorts] = useState("");
  const draftPorts = (draft.sshPorts ?? []).join(", ");
  const portsText = parseSSHPorts(typedPorts).join(", ") === draftPorts ? typedPorts : draftPorts;
  return (
    <details
      className="site-network-advanced astribot-disclosure"
      open={open}
      onToggle={(event) => onToggle(event.currentTarget.open)}
    >
      <DisclosureSummary title={t("未分类 SSH 候选", "Unclassified SSH candidates")}>
        <span className={`site-network-toggle-pill${draft.includeUnclassified ? " is-on" : ""}`}>
          {draft.includeUnclassified ? t("已开启", "On") : t("已关闭", "Off")}
        </span>
      </DisclosureSummary>
      <div className="site-network-advanced-fields">
        <UnclassifiedSwitch
          on={Boolean(draft.includeUnclassified)}
          locked={locked}
          zh={zh}
          onUpdateDraft={onUpdateDraft}
        />
        {draft.includeUnclassified && (
          <PortsField
            value={portsText}
            locked={locked}
            zh={zh}
            onChange={(text) => {
              const sshPorts = parseSSHPorts(text);
              setTypedPorts(text);
              onUpdateDraft((cur) => ({ ...cur, sshPorts }));
            }}
          />
        )}
      </div>
    </details>
  );
}

type SiteScanScopeProps = {
  draft: SiteNetworkDiscovery;
  validation: string;
  unclassifiedOpen: boolean;
  locked: boolean;
  zh: boolean;
  onToggleUnclassified: (open: boolean) => void;
  onUpdateDraft: UpdateDraft;
};

// What a scan of the site covers: its extra ranges, and whether unknown SSH hosts are listed too.
export function SiteScanScope({
  draft,
  validation,
  unclassifiedOpen,
  locked,
  zh,
  onToggleUnclassified,
  onUpdateDraft,
}: SiteScanScopeProps) {
  const t = bilingual(zh);
  return (
    <section className="site-network-editor-col">
      <div className="site-network-col-meta">
        <h4 className="site-network-group-title">
          <Radar size={16} aria-hidden="true" />
          {t("扫描范围", "Scan scope")}
        </h4>
        <p className="site-network-group-desc">
          {t(
            "每次扫描包含 Hub 直连的私网，可在此补充额外 IPv4 网段。",
            "Each scan includes Hub-connected private networks. Add extra IPv4 ranges here.",
          )}
        </p>
      </div>
      <div className="site-network-group-fields">
        <div className="site-network-field-head">
          <strong>{t("额外扫描网段", "Additional scan ranges")}</strong>
          <small>
            {t(
              "支持 1–8 条不重复 IPv4 网段（/22 到 /32）",
              "1–8 unique IPv4 prefixes (/22 to /32)",
            )}
          </small>
        </div>
        <ScanRanges
          ranges={draft.ranges}
          validation={validation}
          locked={locked}
          zh={zh}
          onUpdateDraft={onUpdateDraft}
        />
        <UnclassifiedCandidates
          draft={draft}
          open={unclassifiedOpen}
          locked={locked}
          zh={zh}
          onToggle={onToggleUnclassified}
          onUpdateDraft={onUpdateDraft}
        />
      </div>
    </section>
  );
}
