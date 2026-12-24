import { FleetPagination } from "../components/FleetPagination";
import { bilingual } from "../i18n";
import {
  LIVE_ROBOTS_PER_PAGE,
  LIVE_STREAM_CHOICES,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import type { FleetViewMode } from "../lib/stationFleetFilters";

export interface StationsPhaseControl {
  value: string;
  tabs: { value: string; label: string }[];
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

function CardPreviewOptions({ live, zh }: { live: LiveControl; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <>
      <div className="stations-segments" role="group" aria-label={t("卡片预览模式", "Card preview mode")}>
        <button type="button" aria-pressed={live.cardLive} onClick={() => live.onCardLive(true)}>
          {t("实时视频", "Live")}
        </button>
        <button type="button" aria-pressed={!live.cardLive} onClick={() => live.onCardLive(false)}>
          {t("静态图", "Stills")}
        </button>
      </div>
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
    </>
  );
}

function ViewOptions({ view, zh }: { view: StationsViewControl; zh: boolean }) {
  const { live } = view;
  return (
    <div className="stations-view-options">
      {view.mode === "cards" && (
        <>
          <label>
            {bilingual(zh)("每页", "Per page")}{" "}
            <select
              value={view.cardPageSize}
              onChange={(event) => view.onCardPageSize(Number(event.target.value))}
            >
              {[12, 24, 48, 96].map((size) => (
                <option key={size}>{size}</option>
              ))}
            </select>
          </label>
          {live && <CardPreviewOptions live={live} zh={zh} />}
        </>
      )}
      {view.mode === "cards" && (
        <FleetPagination page={view.cardPage} pageCount={view.cardPages} zh={zh} onPage={view.onCardPage} />
      )}
    </div>
  );
}

export function StationsTabsRow({
  phase,
  view,
  zh,
}: {
  phase: StationsPhaseControl;
  view: StationsViewControl;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="stations-tabs-row">
      <div className="stations-phase-tabs" role="group" aria-label={t("按状态筛选", "Filter by status")}>
        {phase.tabs.map((tab) => (
          <button
            key={tab.value}
            type="button"
            aria-pressed={phase.value === tab.value}
            onClick={() => phase.onChange(tab.value)}
          >
            {tab.label}
            <span>{phase.count(tab.value)}</span>
          </button>
        ))}
      </div>
      <ViewOptions view={view} zh={zh} />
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
    </div>
  );
}
