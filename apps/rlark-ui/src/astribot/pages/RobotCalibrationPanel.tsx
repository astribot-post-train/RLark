import { useEffect, useState, type ReactNode } from "react";
import { ScanEye } from "lucide-react";
import { stationsApi, type RobotRef } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { ErrorNotice } from "../components/ErrorNotice";
import { StatusPill } from "../components/StatusPill";
import { useAbortableRead } from "../components/useAbortableRead";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { parseJSON } from "../lib/parseJSON";
import {
  calibratedCameraName, calibratedCameras, calibratedOn, calibrationReadError, correctionSize, whyNotCalibrated,
  type CalibrationPose, type CalibrationRecord, type CalibrationRound, type CalibrationTry,
} from "../lib/robotCalibration";
import { stationFormatters } from "../lib/stationFormat";
import { DetailField } from "./StationFields";
import type { StationView } from "./stationView";
import "./RobotCalibrationPanel.css";

// The robot's camera calibration: the one in force as its Node carries it, and its rounds, read when they are opened.
export function RobotCalibrationPanel({ view, onSaved }: { view: StationView; onSaved: () => void }) {
  const { item, labels, hasNode, calibrationNote, zh } = view;
  const t = bilingual(zh);
  const { name, namespace } = item.metadata;
  const inForce = parseJSON<CalibrationRecord | null>(calibrationNote, null);
  const { pending, error, run } = useAction();
  const clear = async () => {
    const question = t(
      `清掉 ${name} 的相机标定？\n\n换过或碰过相机时用。清掉后机器人算没标定，应用按相机的设计位置使用它们，直到重新标定。历次记录都保留。`,
      `Clear the camera calibration of ${name}?\n\nFor a camera that was changed or knocked. The robot then counts as not calibrated, and applications take its cameras to be where they were designed to be until it is calibrated again. Its rounds are kept.`,
    );
    if (!(await confirmInPage(question, t("清掉标定", "Clear calibration"), zh, true))) return;
    await run(async () => {
      await stationsApi.setCalibration(name, namespace, "");
      onSaved();
    });
  };

  let state = t("没有标定，应用按相机的设计位置使用它们。", "Not calibrated: applications take the cameras to be where they were designed to be.");
  if (!hasNode) state = t("现在读不到这台机器人的节点，不知道它有没有标定。", "The robot's Node is away, so whether it is calibrated is not known.");
  if (inForce) {
    state = calibratedOn(labels)
      ? t(`${inForce.date} 标定，带“已标定”标签。`, `Calibrated on ${inForce.date}; the robot carries the label Calibrated.`)
      : t(
          `${inForce.date} 标定，正在生效，但不带“已标定”标签：${whyNotCalibrated(inForce, zh)}。`,
          `Calibrated on ${inForce.date} and in force, but without the label Calibrated: ${whyNotCalibrated(inForce, zh)}.`,
        );
  }
  return (
    <section className="station-calibration" aria-label={t("相机标定", "Camera calibration")}>
      <div className="station-detail-robot-head">
        <h4>
          <ScanEye size={14} aria-hidden="true" />
          {t("相机标定", "Camera calibration")}
        </h4>
        {inForce && (
          <button type="button" className="secondary-button" disabled={pending} onClick={() => void clear()}>
            {t("清掉标定", "Clear calibration")}
          </button>
        )}
      </div>
      <p className="station-detail-note">{state}</p>
      <ErrorNotice message={error} />
      {inForce && <CalibratedCameras record={inForce} zh={zh} />}
      <Disclosure summary={t("历次标定", "Calibration rounds")}>
        <CalibrationRounds robot={{ name, namespace }} inForce={inForce?.id} zh={zh} />
      </Disclosure>
    </section>
  );
}

// What it holds is there only while it is open, so nothing is read before.
function Disclosure({ summary, children }: { summary: ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>{summary}</summary>
      {open && <div className="station-calibration-body">{children}</div>}
    </details>
  );
}

function ReadStatus({ read, zh }: { read: ReturnType<typeof useAbortableRead>; zh: boolean }) {
  const t = bilingual(zh);
  if (read.loading) return <p className="station-detail-note" role="status">{t("正在读取…", "Loading…")}</p>;
  return (
    <ErrorNotice
      message={read.error}
      className="station-detail-alert"
      retry={{ label: t("重试", "Retry"), onRetry: read.reload }}
    />
  );
}

function CalibratedCameras({ record: { cameras, rejected }, zh }: { record: CalibrationRecord; zh: boolean }) {
  const t = bilingual(zh);
  const outcome = (camera: string) => {
    const why = rejected?.[camera];
    if (!why) return cameras[camera] ? t("合格", "Passed") : t("没有修正", "Not corrected");
    return t("不合格：", "Failed: ") + why + (cameras[camera] ? t("（沿用以前的修正）", " (an earlier correction is kept)") : "");
  };
  return (
    <div className="station-images-table-wrap">
      <table className="station-images-table">
        <thead>
          <tr>
            <th scope="col">{t("相机", "Camera")}</th>
            <th scope="col">{t("修正量", "Correction")}</th>
            <th scope="col">{t("检验误差", "Test error")}</th>
            <th scope="col">{t("结果", "Outcome")}</th>
          </tr>
        </thead>
        <tbody>
          {calibratedCameras.map((camera) => {
            const measured = cameras[camera];
            const size = measured && correctionSize(measured.correction);
            return (
              <tr key={camera}>
                <th scope="row">{calibratedCameraName(camera, zh)}</th>
                <td>{size ? `${size.mm.toFixed(1)} mm · ${size.degrees.toFixed(2)}°` : "—"}</td>
                <td>{measured?.residual_mm == null ? "—" : `${measured.residual_mm.toFixed(1)} mm`}</td>
                <td>{outcome(camera)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

// A round that finishes is put in force, so the rounds are read again when another one is.
function CalibrationRounds({ robot, inForce, zh }: { robot: RobotRef; inForce?: string; zh: boolean }) {
  const t = bilingual(zh);
  const [rounds, setRounds] = useState<CalibrationRound[]>();
  const read = useAbortableRead(async (signal) => {
    const { items } = await stationsApi.calibrations(robot.name, robot.namespace, signal);
    if (!signal.aborted) setRounds(items);
  }, [robot.name, robot.namespace, inForce], { errorText: (reason) => calibrationReadError(reason, zh) });
  if (!rounds || read.error) return <ReadStatus read={read} zh={zh} />;
  if (!rounds.length) return <p className="station-detail-note">{t("这台机器人还没标定过。", "This robot has never been calibrated.")}</p>;
  return rounds.map((round) => (
    <Disclosure key={round.id} summary={<RoundSummary round={round} inForce={round.id === inForce} zh={zh} />}>
      <RoundDetail robot={robot} round={round} zh={zh} />
    </Disclosure>
  ));
}

function RoundSummary({ round, inForce, zh }: { round: CalibrationRound; inForce: boolean; zh: boolean }) {
  const t = bilingual(zh);
  let outcome = <StatusPill tone="status-pending">{t("没做完", "Unfinished")}</StatusPill>;
  if (round.finished_at)
    outcome = round.passed
      ? <StatusPill tone="status-online">{t("合格", "Passed")}</StatusPill>
      : <StatusPill tone="status-failed">{t("没通过", "Not passed")}</StatusPill>;
  return (
    <span className="station-calibration-round">
      <strong>{stationFormatters(zh).stamp(round.started_at)}</strong>
      {outcome}
      {inForce && <StatusPill tone="status-running">{t("生效中", "In force")}</StatusPill>}
      <small>{[round.place, round.holder].filter(Boolean).join(" · ")}</small>
    </span>
  );
}

function RoundDetail({ robot, round: listed, zh }: { robot: RobotRef; round: CalibrationRound; zh: boolean }) {
  const t = bilingual(zh);
  const [{ round, poses }, setAnswer] = useState<{ round: CalibrationRound; poses?: CalibrationPose[] }>({ round: listed });
  const read = useAbortableRead(async (signal) => {
    const answer = await stationsApi.calibration(robot.name, robot.namespace, listed.id, signal);
    if (!signal.aborted) setAnswer(answer);
  }, [robot.name, robot.namespace, listed.id, listed.finished_at], { errorText: (reason) => calibrationReadError(reason, zh) });
  const { stamp } = stationFormatters(zh);
  return (
    <>
      {round.record ? (
        <>
          {!round.passed && <p className="station-detail-note">{t("没通过：", "Not passed: ")}{whyNotCalibrated(round.record, zh)}</p>}
          <CalibratedCameras record={round.record} zh={zh} />
        </>
      ) : (
        <p className="station-detail-note">{t("还没有结果：正在标，或中途停了。", "No result: it is still running, or it stopped halfway.")}</p>
      )}
      <dl className="station-detail-fields station-calibration-facts">
        <DetailField label={t("方法", "Method")}>{round.method}</DetailField>
        <DetailField label={t("局", "Episode")}>{round.episode || "—"}</DetailField>
        <DetailField label={t("代码版本", "Code version")}>{round.code || "—"}</DetailField>
        <DetailField label={t("记录人", "Written by")}>{round.created_by}</DetailField>
        <DetailField label={t("完成时间", "Finished")}>{stamp(round.finished_at ?? undefined)}</DetailField>
      </dl>
      {poses && !read.error ? (
        poses.map((pose) => (
          <Disclosure key={pose.number} summary={poseSummary(pose, zh)}>
            <PoseDetail robot={robot} round={round.id} pose={pose} zh={zh} />
          </Disclosure>
        ))
      ) : (
        <ReadStatus read={read} zh={zh} />
      )}
      {poses?.length === 0 && <p className="station-detail-note">{t("没有姿势记录。", "No poses were kept.")}</p>}
    </>
  );
}

function poseSummary({ number, record: { tries = [] } }: CalibrationPose, zh: boolean) {
  const t = bilingual(zh);
  return [
    t(`姿势 ${number}`, `Pose ${number}`),
    t(`试了 ${tries.length} 次`, `tries: ${tries.length}`),
    tries.at(-1)?.refused && t("走不到", "not reached"),
  ].filter(Boolean).join(" · ");
}

function PoseDetail({ robot, round, pose, zh }: { robot: RobotRef; round: string; pose: CalibrationPose; zh: boolean }) {
  const t = bilingual(zh);
  const { tries = [], read = [] } = pose.record;
  return (
    <>
      <p className="station-detail-note">
        {t("读到：", "Read: ")}{read.join(t("；", "; ")) || t("没有标签", "no tag")}
      </p>
      <div className="station-calibration-pictures">
        {pose.pictures.map((picture) => (
          <PosePicture key={picture} robot={robot} round={round} pose={pose.number} picture={picture} zh={zh} />
        ))}
      </div>
      {tries.map((attempt, index) => <PoseTry key={index} attempt={attempt} number={index + 1} zh={zh} />)}
    </>
  );
}

function PosePicture({ robot, round, pose, picture, zh }: {
  robot: RobotRef;
  round: string;
  pose: number;
  picture: string;
  zh: boolean;
}) {
  const [url, setURL] = useState("");
  const read = useAbortableRead(async (signal) => {
    const jpeg = await stationsApi.calibrationPicture(robot.name, robot.namespace, round, pose, picture, signal);
    if (!signal.aborted) setURL(URL.createObjectURL(jpeg));
  }, [robot.name, robot.namespace, round, pose, picture], { errorText: (reason) => calibrationReadError(reason, zh) });
  useEffect(() => () => URL.revokeObjectURL(url), [url]);
  const [, camera, attempt] = picture.match(/^(.*)_(\d+)$/) ?? [picture, picture, "1"];
  const caption = `${calibratedCameraName(camera, zh)} · ${bilingual(zh)(`第 ${attempt} 次`, `try ${attempt}`)}`;
  return (
    <figure>
      {url ? <a href={url} target="_blank" rel="noreferrer"><img src={url} alt={caption} /></a> : <ReadStatus read={read} zh={zh} />}
      <figcaption>{caption}</figcaption>
    </figure>
  );
}

function PoseTry({ attempt, number, zh }: { attempt: CalibrationTry; number: number; zh: boolean }) {
  const t = bilingual(zh);
  const { target = {}, action, state, measured, joints, tags = {}, refused } = attempt;
  const hands: Record<string, string> = { left: t("左手目标", "Left hand's target"), right: t("右手目标", "Right hand's target") };
  return (
    <div className="station-calibration-try">
      <h5>{t(`第 ${number} 次`, `Try ${number}`)}</h5>
      {refused && <p className="station-detail-note">{t("走不到：", "Not reached: ")}{refused}</p>}
      {Object.entries(target).map(([hand, { xyz, rotation }]) => (
        <Numbers key={hand} title={`${hands[hand]} ${xyz.map((value) => value.toFixed(3)).join(", ")} m`} rows={rotation} />
      ))}
      {action && <Numbers title={t(`发出的 action（${action.length} 步）`, `Action sent (${action.length} steps)`)} rows={action} />}
      {joints && <Numbers title={t("关节角", "Joints")} rows={joints.map((value) => [value])} />}
      {state && <Numbers title={t("到位后的指令状态", "Commanded state after arriving")} rows={state.map((value) => [value])} />}
      {measured && <Numbers title={t("到位后的实测状态", "Measured state after arriving")} rows={measured.map((value) => [value])} />}
      {Object.entries(tags).filter(([, seen]) => seen.length).map(([camera, seen]) => (
        <Numbers
          key={camera}
          title={`${calibratedCameraName(camera, zh)}${t("读到的标签 ", " read tags ")}${seen.map(({ id }) => id).join(", ")}`}
          rows={seen.map(({ pixels }) => pixels.flat())}
          names={seen.map(({ id }) => id)}
          digits={1}
        />
      ))}
    </div>
  );
}

// An array folded away under its title: a line for each row, by its number or name.
function Numbers({ title, rows, names, digits = 3 }: { title: string; rows: number[][]; names?: number[]; digits?: number }) {
  return (
    <details>
      <summary>{title}</summary>
      <pre>
        {rows
          .map((row, index) => [String(names?.[index] ?? index + 1).padStart(3), ...row.map((value) => value.toFixed(digits).padStart(8))].join(" "))
          .join("\n")}
      </pre>
    </details>
  );
}
