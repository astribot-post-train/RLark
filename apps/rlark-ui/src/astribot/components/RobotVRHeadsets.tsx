import type { RobotSSH } from "../api.js";
import { bilingual } from "../i18n.js";
import { headsetState } from "../lib/robotVR.js";
import { CopyButton } from "./CopyButton.js";

// The headsets plugged into the robots' Orins, and the adb keys a headset is asked to trust.
export function RobotVRHeadsets({ robots, zh }: { robots: RobotSSH[]; zh: boolean }) {
  const t = bilingual(zh);
  // Every Orin's adb server offers the same keys (the vendor image's and RLark's site key), so a headset that allows
  // one of them once is trusted on every robot: each key once, by its fingerprint, the one headsets are asked for first.
  const adbKeys = [...new Map(robots.flatMap((robot) => robot.vr?.keys ?? []).map((key) => [key.fingerprint, key])).values()]
    .sort((a, b) => Number(b.role === "prompt") - Number(a.role === "prompt"));
  return (
    <>
      <div className="storage-table-heading">
        <div>
          <strong>{t("VR 头显", "VR headsets")}</strong>
          <small>
            {t(
              "插在机器人 Orin 上的头显（每 10 秒读一次）。头显的“允许 USB 调试”弹窗显示的是下面第一把公钥的指纹；勾“始终允许”后，头显插到任何一台机器人上都不用再授权。头显状态只用于显示，不影响机器人使用。",
              "Headsets plugged into a robot's Orin (read every 10 s). A headset's USB debugging prompt shows the first key's fingerprint below; once it is always allowed, the headset is trusted on every robot. The state is shown only: the robot's use does not depend on it.",
            )}
          </small>
        </div>
      </div>
      {adbKeys.length > 0 && (
        <div className="robot-vr-keys">
          {adbKeys.map((key) => (
            <div key={key.fingerprint} className="robot-ssh-key">
              <span className="muted">{key.role === "prompt" ? t("弹窗询问的公钥", "Prompted key") : t("站点公钥", "Site key")}</span>
              <code title={key.public}>{key.fingerprint}</code>
              <CopyButton value={key.public} zh={zh} iconOnly />
            </div>
          ))}
        </div>
      )}
      <HeadsetTable robots={robots} prompted={adbKeys.find((key) => key.role === "prompt")?.fingerprint ?? "—"} zh={zh} />
    </>
  );
}

// prompted is the fingerprint an unauthorized headset asks about.
function HeadsetTable({ robots, prompted, zh }: { robots: RobotSSH[]; prompted: string; zh: boolean }) {
  const t = bilingual(zh);
  const headsets = robots.flatMap((robot) => (robot.vr?.headsets ?? []).map((headset) => ({ robot, headset })));
  const trust = (usb: string) => {
    if (usb === "unauthorized") return <>{t("待授权：", "To allow: ")}<code>{prompted}</code></>;
    if (usb === "device") return t("已信任上面的公钥之一", "Trusts one of the keys above");
    return <span className="muted">—</span>;
  };
  return (
    <table>
      <thead>
        <tr>
          <th>{t("头显", "Headset")}</th>
          <th>{t("序列号", "Serial")}</th>
          <th>{t("机器人", "Robot")}</th>
          <th>{t("状态", "State")}</th>
          <th>{t("公钥", "Key")}</th>
        </tr>
      </thead>
      <tbody>
        {headsets.length === 0 && <tr><td colSpan={5} className="muted">{t("没有机器人插着头显", "No robot has a headset plugged in")}</td></tr>}
        {headsets.map(({ robot, headset }) => {
          const state = headsetState(headset, zh);
          return (
            <tr key={`${robot.namespace}/${robot.name}/${headset.serial}`}>
              <td>{headset.name || "—"}</td>
              <td><code>{headset.serial}</code></td>
              <td>{robot.displayName || robot.name}</td>
              <td className={state.tone === "ready" ? "" : "robot-vr-warn"}>{state.text}</td>
              <td>{trust(headset.usb)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
