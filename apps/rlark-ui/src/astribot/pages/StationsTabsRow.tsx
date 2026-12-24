import { FleetPagination } from "../components/FleetPagination";
import { bilingual } from "../i18n";
import { CAMERA_FPS_OPTIONS, type CameraFps } from "../lib/cameraRequests";
import {
  CAMERA_STREAMS_PER_VIEWER,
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
  // The live-stream settings; the guest page shows snapshots only and leaves them out.
  live?: {
    cardLive: boolean;
    onCardLive: (live: boolean) => void;
    liveStreams: LiveStreamChoice;
    onLiveStreams: (choice: LiveStreamChoice) => void;
    fps: CameraFps;
    onFps: (fps: CameraFps) => void;
  };
  cardPage: number;
  cardPages: number;
  onCardPage: (page: number) => void;
}

function streamChoiceLabel(choice: LiveStreamChoice, zh: boolean): string {
  const t = bilingual(zh);
  if (choice === "all") return `${t("全部", "All")} (≤ ${CAMERA_STREAMS_PER_VIEWER})`;
  return t(`${choice} 路`, `${choice} ${choice === 1 ? "stream" : "streams"}`);
}

type LiveControl = NonNullable<StationsViewControl["live"]>;

function CardPreviewOptions({ live, zh }: { live: LiveControl; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <>
      <div className="stations-segments" role="group" aria-label={t("卡片预览模式", "Card preview mode")}>
        <button type="button" aria-pressed={live.cardLive} onClick={() => live.onCardLive(true)}>
          {t("实时流", "Live")}
        </button>
        <button type="button" aria-pressed={!live.cardLive} onClick={() => live.onCardLive(false)}>
          {t("省流抽帧", "Snapshots")}
        </button>
      </div>
      <select
        value={live.liveStreams}
        aria-label={t("最多几路实时流", "Maximum live streams")}
        title={t(
          `最多同时几路实时流；“全部”是本页所有机器人，每人最多 ${CAMERA_STREAMS_PER_VIEWER} 路`,
          `How many robots stream at once; “All” is every robot on this page, at most ${CAMERA_STREAMS_PER_VIEWER} per viewer`,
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

function CameraRateSelect({ live, zh }: { live: LiveControl; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <select
      value={live.fps}
      aria-label={t("相机帧率", "Camera frame rate")}
      title={t(
        "所有画面（卡片、监控墙、放大预览）的实时流帧率",
        "Live frame rate of every picture: cards, camera wall and enlarged preview",
      )}
      onChange={(event) => live.onFps(Number(event.target.value) as CameraFps)}
    >
      {CAMERA_FPS_OPTIONS.map((rate) => (
        <option key={rate} value={rate}>
          {rate} FPS
        </option>
      ))}
    </select>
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
      {live && view.mode !== "table" && <CameraRateSelect live={live} zh={zh} />}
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
