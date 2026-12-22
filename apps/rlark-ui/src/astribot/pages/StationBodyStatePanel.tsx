import { Fragment, useEffect, useId, useState } from "react";
import { Activity } from "lucide-react";
import { stationsApi } from "../api";
import { bilingual } from "../i18n";
import { partLabel, type BodyCapabilities, type StationBodyState } from "../lib/bodyCapabilities";
import "./StationBodyStatePanel.css";

const SAMPLE_STATUS_LABELS: Record<string, [string, string]> = {
  live: ["实时", "Live"],
  stale: ["已过期", "Stale"],
};

const BODY_STATE_MESSAGES: Record<string, [string, string]> = {
  unsupported: [
    "该型号或硬件变体暂无本体观测配置",
    "Body observation is unavailable for this model or variant",
  ],
  unavailable: ["本体采集器未就绪", "Body observer is not ready"],
};

const positionAxes = ["X", "Y", "Z"];
const orientationAxes = [...positionAxes, "W"];

const formatAxisValue = (number?: number) =>
  number === undefined
    ? "—"
    : (Math.abs(number) < 0.0005 ? 0 : number).toFixed(3);

function SampleStatus({ state, age, zh }: { state?: string; age?: number; zh: boolean }) {
  const t = bilingual(zh);
  const [zhLabel, enLabel] = SAMPLE_STATUS_LABELS[state ?? ""] ?? ["待上报", "Waiting"];
  const detail =
    age === undefined
      ? undefined
      : t(`${age.toFixed(1)} 秒前收到`, `Received ${age.toFixed(1)} s ago`);
  return (
    <span className="station-body-state" data-state={state} title={detail}>
      {t(zhLabel, enLabel)}
    </span>
  );
}

function PoseValues({ axes, values }: { axes: string[]; values?: number[] }) {
  return (
    <span className="station-body-vector">
      {axes.map((axis, i) => (
        <span className="station-body-axis" key={axis}>
          <small>{axis}</small>
          <span>{formatAxisValue(values?.[i])}</span>
        </span>
      ))}
    </span>
  );
}

function useStationBodyState(name: string, clusterID: string, uid: string) {
  const [data, setData] = useState<StationBodyState>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setData(undefined);
    setFailed(false);
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let busy = false;
    const poll = async () => {
      if (busy || document.hidden || controller.signal.aborted) return;
      busy = true;
      try {
        const result = await stationsApi.bodyState(name, clusterID, uid, controller.signal);
        if (controller.signal.aborted) return;
        setData(result);
        setFailed(false);
      } catch {
        if (controller.signal.aborted) return;
        setData(undefined);
        setFailed(true);
      } finally {
        busy = false;
        if (!controller.signal.aborted && !document.hidden) timer = setTimeout(poll, 1000);
      }
    };
    const visibility = () => {
      clearTimeout(timer);
      if (!document.hidden) void poll();
    };
    document.addEventListener("visibilitychange", visibility);
    void poll();
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      clearTimeout(timer);
      controller.abort();
    };
  }, [name, clusterID, uid]);

  return { data, failed };
}

function EndpointPosesTable({
  headingId,
  data,
  zh,
}: {
  headingId: string;
  data: StationBodyState;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const endpoints = data.capabilities?.endpoints ?? [];
  return (
    <>
      <h5 id={`${headingId}-poses`}>{t("末端位姿", "Endpoint poses")}</h5>
      <div
        className="station-body-table-wrap"
        role="region"
        aria-labelledby={`${headingId}-poses`}
        tabIndex={0}
      >
        <table
          className="station-body-table station-body-poses"
          aria-labelledby={`${headingId}-poses`}
        >
          <colgroup>
            <col className="station-body-label-col" />
            <col className="station-body-position-col" />
            <col />
            <col className="station-body-frame-col" />
            <col className="station-body-status-col" />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">{t("部件", "Component")}</th>
              <th scope="col">{t("位置", "Position")}</th>
              <th scope="col">{t("四元数", "Quaternion")}</th>
              <th scope="col">{t("坐标系", "Frame")}</th>
              <th scope="col">{t("状态", "Status")}</th>
            </tr>
          </thead>
          <tbody>
            {endpoints.map((id) => {
              const sample = data.snapshot?.endpoints.find((item) => item.id === id);
              const live = sample?.state === "live";
              return (
                <tr key={id}>
                  <th scope="row">{partLabel(id, zh)}</th>
                  <td>
                    <PoseValues axes={positionAxes} values={live ? sample.position : undefined} />
                  </td>
                  <td>
                    <PoseValues
                      axes={orientationAxes}
                      values={live ? sample.quaternion : undefined}
                    />
                  </td>
                  <td className="station-body-frame">
                    {live ? sample.frame || t("未提供", "Not provided") : "—"}
                  </td>
                  <td>
                    <SampleStatus state={sample?.state} age={sample?.ageSeconds} zh={zh} />
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </>
  );
}

type JointGroup = BodyCapabilities["jointGroups"][number] & {
  sample?: NonNullable<StationBodyState["snapshot"]>["joints"][number];
};

function JointsHead({ groups, zh }: { groups: JointGroup[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <thead>
      <tr>
        <th scope="col" rowSpan={2}>
          {t("编号", "Joint no.")}
        </th>
        {groups.map((group) => (
          <th scope="colgroup" colSpan={2} key={group.id}>
            <span className="station-body-joint-group">
              <span className="station-body-group-label">{partLabel(group.id, zh)}</span>
              <span className="station-body-dimension">
                {group.dimensions}
                {t(" 维", " values")}
              </span>
              <SampleStatus state={group.sample?.state} age={group.sample?.ageSeconds} zh={zh} />
            </span>
          </th>
        ))}
      </tr>
      <tr>
        {groups.map((group) => (
          <Fragment key={group.id}>
            <th className="station-body-group-start" scope="col">
              {t("位置", "Position")} <small>{group.positionUnit ?? t("原始值", "raw")}</small>
            </th>
            <th scope="col">
              {t("速度", "Velocity")} <small>{group.velocityUnit ?? t("原始值", "raw")}</small>
            </th>
          </Fragment>
        ))}
      </tr>
    </thead>
  );
}

// One joint's position and velocity in its group's two columns; empty when the group has fewer joints.
function JointCells({ group, joint, zh }: { group: JointGroup; joint: number; zh: boolean }) {
  if (joint >= group.dimensions) {
    const label = bilingual(zh)("不适用", "Not applicable");
    return (
      <>
        <td className="station-body-group-start" data-missing={true} aria-label={label} />
        <td data-missing={true} aria-label={label} />
      </>
    );
  }
  const live = group.sample?.state === "live" ? group.sample : undefined;
  return (
    <>
      <td className="station-body-group-start" data-missing={false}>
        {formatAxisValue(live?.position?.[joint])}
      </td>
      <td data-missing={false}>{formatAxisValue(live?.velocity?.[joint])}</td>
    </>
  );
}

function JointsTable({
  headingId,
  data,
  zh,
}: {
  headingId: string;
  data: StationBodyState;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const groups: JointGroup[] = (data.capabilities?.jointGroups ?? []).map((group) => ({
    ...group,
    sample: data.snapshot?.joints.find((item) => item.id === group.id),
  }));
  const jointRows = Math.max(0, ...groups.map((group) => group.dimensions));
  return (
    <>
      <h5 id={`${headingId}-joints`}>{t("关节位置与速度", "Joint position and velocity")}</h5>
      <div
        className="station-body-table-wrap"
        role="region"
        aria-labelledby={`${headingId}-joints`}
        tabIndex={0}
      >
        <table
          className="station-body-table station-body-joints"
          aria-labelledby={`${headingId}-joints`}
        >
          <colgroup>
            <col className="station-body-label-col" />
          </colgroup>
          {groups.map((group) => (
            <colgroup key={group.id} span={2} />
          ))}
          <JointsHead groups={groups} zh={zh} />
          <tbody>
            {Array.from({ length: jointRows }, (_, joint) => (
              <tr key={joint}>
                <th scope="row">{joint + 1}</th>
                {groups.map((group) => (
                  <JointCells key={group.id} group={group} joint={joint} zh={zh} />
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

export function StationBodyStatePanel({
  name,
  clusterID,
  uid,
  zh,
}: {
  name: string;
  clusterID: string;
  uid: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const headingId = useId();
  const { data, failed } = useStationBodyState(name, clusterID, uid);
  const variant = data?.capabilities?.variants.find((item) => item.id === data?.body);
  const [zhStateMsg, enStateMsg] = BODY_STATE_MESSAGES[data?.state ?? ""] ?? [
    "正在读取本体状态…",
    "Reading body state…",
  ];
  const unavailableText = failed
    ? t("暂时无法读取本体状态", "Body state is temporarily unavailable")
    : t(zhStateMsg, enStateMsg);

  return (
    <section className="station-body" aria-labelledby={headingId}>
      <header className="station-body-heading">
        <h4 id={headingId}>
          <Activity size={16} aria-hidden="true" />
          {t("本体状态", "Body state")}
        </h4>
        {variant && (
          <p>
            <code>{variant.id}</code>
            <span>
              {t("配置相机", "Configured cameras")} ·{" "}
              {variant.cameras.map((camera) => partLabel(camera, zh)).join(" / ")}
            </span>
          </p>
        )}
      </header>
      <div className="station-body-content">
        {data?.state !== "available" ? (
          <p className="muted" role="status">
            {unavailableText}
          </p>
        ) : (
          <>
            <EndpointPosesTable headingId={headingId} data={data} zh={zh} />
            <JointsTable headingId={headingId} data={data} zh={zh} />
          </>
        )}
      </div>
    </section>
  );
}
