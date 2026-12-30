import { bilingual } from "../i18n";
import {
  LIVE_ROBOTS_PER_PAGE,
  LIVE_STREAM_CHOICES,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import type { FleetViewMode } from "../lib/stationFleetFilters";
import type { ReactNode } from "react";

export interface StationsPhaseTab {
  value: string;
  label: string;
  // Optional overrides so admin can expose summary-backed pills (Run occupied, Alerts, Vendor-held)
  // while the guest page keeps its simple phase tabs.
  count?: number;
  active?: boolean;
  onSelect?: () => void;
}

export interface StationsPhaseControl {
  value: string;
  tabs: StationsPhaseTab[];
  count: (value: string) => number;
  onChange: (value: string) => void;
}

export interface StationsViewControl {
  mode: FleetViewMode;
  onChange: (mode: FleetViewMode) => void;
  modes: [FleetViewMode, string][];
  cardPageSize: number;
  onCardPageSize: (size: number) => void;
  // The live-stream settings; the guest page shows stills only and leaves them out.
  live?: {
    cardLive: boolean;
    onCardLive: (live: boolean) => void;
    liveStreams: LiveStreamChoice;
    onLiveStreams: (choice: LiveStreamChoice) => void;
  };
  cardPage: number;
  cardPages: number;
  onCardPage: (page: number) => void;
}

function streamChoiceLabel(choice: LiveStreamChoice, zh: boolean): string {
  const t = bilingual(zh);
  if (choice === "all") return `${t("全部", "All")} (≤ ${LIVE_ROBOTS_PER_PAGE})`;
  return t(`${choice} 台`, `${choice} ${choice === 1 ? "robot" : "robots"}`);
}

type LiveControl = NonNullable<StationsViewControl["live"]>;

export function CardLiveToggle({ live, zh }: { live: LiveControl; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="stations-segments stations-live-toggle" role="group" aria-label={t("卡片预览模式", "Card preview mode")}>
      <button type="button" aria-pressed={live.cardLive} onClick={() => live.onCardLive(true)}>
        {t("实时", "Live")}
      </button>
      <button type="button" aria-pressed={!live.cardLive} onClick={() => live.onCardLive(false)}>
        {t("静态图", "Stills")}
      </button>
    </div>
  );
}

export function CardStreamSelect({ live, zh }: { live: LiveControl; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <select
      value={live.liveStreams}
      aria-label={t("最多几台播实时视频", "Maximum live robots")}
      title={t(
        `最多同时几台机器人播实时视频；“全部”是本页所有机器人，最多 ${LIVE_ROBOTS_PER_PAGE} 台`,
        `How many robots play live at once; “All” is every robot on this page, at most ${LIVE_ROBOTS_PER_PAGE}`,
      )}
      onChange={(event) =>
        live.onLiveStreams(
          LIVE_STREAM_CHOICES.find((value) => String(value) === event.target.value)!,
        )
      }
    >
      {LIVE_STREAM_CHOICES.map((choice) => (
        <option key={choice} value={choice}>
          {streamChoiceLabel(choice, zh)}
        </option>
      ))}
    </select>
  );
}

export function StationsTabsRow({
  phase,
  view,
  primaryActions,
  zh,
}: {
  phase: StationsPhaseControl;
  view: StationsViewControl;
  primaryActions?: ReactNode;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="stations-tabs-row">
      <div className="stations-phase-tabs" role="group" aria-label={t("按状态筛选", "Filter by status")}>
        {phase.tabs.map((tab) => {
          const active = tab.active ?? phase.value === tab.value;
          const count = tab.count ?? phase.count(tab.value);
          return (
            <button
              key={tab.value || tab.label}
              type="button"
              aria-pressed={active}
              onClick={() => (tab.onSelect ? tab.onSelect() : phase.onChange(tab.value))}
            >
              {tab.label}
              <span>{count}</span>
            </button>
          );
        })}
      </div>
      <div className="stations-row1-right">
        <div className="stations-segments stations-view-switch" role="group" aria-label={t("视图", "View")}>
          {view.modes.map(([mode, label]) => (
            <button
              key={mode}
              type="button"
              aria-pressed={view.mode === mode}
              onClick={() => view.onChange(mode)}
            >
              {label}
            </button>
          ))}
        </div>
        {primaryActions && <div className="stations-primary-actions">{primaryActions}</div>}
      </div>
    </div>
  );
}
