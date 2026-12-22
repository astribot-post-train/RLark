import { bilingual } from "../i18n";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";

// The recovery entry of a station the plane does not see as Bound: the page's normal load re-reads
// the node and the site network, and says where a browser-side check stops.
export interface StationRecheck {
  pending: boolean;
  run: () => void;
}

// The recovery line's Rejoin for a robot. A joined robot submits the station rejoin API; every other
// case only explains why it will not, and then offers the manual entry.
export interface StationRejoinControl {
  liveKey: string;
  notice?: string;
  reason: string;
  pending: boolean;
  task?: RobotRejoinObservation;
  press: () => void;
  manual: () => void;
}

// hint is set only while the robot is offline: the buttons come with it.
export function StationTileRecovery({ hint, recheck, rejoin, observed, zh }: {
  hint: string;
  recheck: StationRecheck;
  rejoin: StationRejoinControl;
  observed?: RobotRejoinObservation;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const alert = observed?.alert;
  return (
    <div
      className={`station-tile-recovery${rejoin.notice && !observed ? " is-unavailable" : ""}${alert ? " is-failed" : ""}`}
      role="note"
    >
      <small
        className="station-tile-recovery-note"
        role={alert ? "alert" : undefined} aria-live="polite" title={observed?.title}
      >
        {observed?.text || rejoin.notice || hint}
      </small>
      {hint && (
        <div className="station-tile-recovery-actions">
          <button type="button" className="station-tile-recheck" disabled={recheck.pending} onClick={recheck.run}>
            {recheck.pending ? t("检测中…", "Checking…") : t("重新检测", "Re-check")}
          </button>
          <button
            type="button" className="station-tile-recheck station-tile-rejoin"
            disabled={recheck.pending || rejoin.pending} title={rejoin.reason} onClick={rejoin.press}
          >
            {rejoin.pending ? t("接入中…", "Rejoining…") : t("重新接入", "Rejoin")}
          </button>
          {(rejoin.notice || rejoin.task?.alert) && (
            <button type="button" className="station-tile-recheck station-tile-rejoin-manual" onClick={rejoin.manual}>
              {t("手动重新接入", "Manual rejoin")}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
