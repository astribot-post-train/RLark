import { useEffect, useState } from "react";
import type { ApiError } from "../../api.js";
import { robotSSHApi, type RobotSSH, type RobotSSHKeys as Keys } from "../api.js";
import { bilingual } from "../i18n.js";
import { CopyButton } from "./CopyButton.js";
import { headsetState } from "../lib/robotVR.js";
import "./robotSSHKeys.css";

// The robots' half of the SSH key page: every key above logs in to each robot's x86 and Orin (the Addon s1u-robot
// places them), and each robot's own keys are listed here, with the ssh_config and known_hosts that reach and trust
// them all. Shown to operators only: the request is refused to others (403), and then nothing is shown.
export function RobotSSHKeys({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  const [robots, setRobots] = useState<RobotSSH[] | null>(null);
  const [error, setError] = useState("");
  const [texts, setTexts] = useState({ ssh_config: "", known_hosts: "" });

  useEffect(() => {
    const controller = new AbortController();
    Promise.all([
      robotSSHApi.list(controller.signal),
      robotSSHApi.text("ssh_config", controller.signal),
      robotSSHApi.text("known_hosts", controller.signal),
    ])
      .then(([list, sshConfig, knownHosts]) => {
        setRobots(list.items);
        setTexts({ ssh_config: sshConfig, known_hosts: knownHosts });
      })
      .catch((reason) => {
        if (!controller.signal.aborted && (reason as ApiError).status !== 403) setError((reason as Error).message);
      });
    return () => controller.abort();
  }, []);

  if (error) {
    return (
      <div className="form-error-banner" role="alert">
        {t("机器人 SSH 公钥和 VR 头显读取失败：", "The robots' SSH keys and VR headsets could not be read: ")}{error}
      </div>
    );
  }
  if (robots === null) return null;
  const keys = (computer: Keys | null, kind: "host" | "clients") =>
    computer === null ? <span className="muted">{t("未上报", "not published")}</span> :
      computer[kind].length === 0 ? <span className="muted">—</span> :
        computer[kind].map((key) => (
          <div key={key} className="robot-ssh-key">
            <code title={key}>{key}</code>
            <CopyButton value={key} zh={zh} iconOnly />
          </div>
        ));
  return (
    <section className="table-panel robot-ssh-keys">
      <div className="storage-table-heading">
        <div>
          <strong>{t("节点公钥", "Node keys")}</strong>
          <small>
            {t(
              "上面每一把公钥都能登录每台机器人的 x86 和 Orin（s1u-robot 放到 astribot 账户）和别的节点（node-ssh-keys 放到 Addon 取值里的账户）。把 ssh_config 和 known_hosts 存到开发机上：ssh <节点名> 进节点或机器人的 x86，ssh <节点名>-orin 经 x86 进 Orin。",
              "Every key above logs in to each robot's x86 and Orin (s1u-robot places it for the astribot account) and to every other node (node-ssh-keys places it for the accounts of its values). Save the ssh_config and known_hosts on your machine: ssh <node> for a node or a robot's x86, ssh <node>-orin for the Orin through it.",
            )}
          </small>
        </div>
        <span className="robot-ssh-actions">
          <CopyButton value={texts.ssh_config} zh={zh} label={t("复制 ssh_config", "Copy ssh_config")} />
          <CopyButton value={texts.known_hosts} zh={zh} label={t("复制 known_hosts", "Copy known_hosts")} />
        </span>
      </div>
      <table>
        <thead>
          <tr>
            <th>{t("机器人", "Robot")}</th>
            <th>{t("x86 地址", "x86 address")}</th>
            <th>{t("x86 主机公钥", "x86 host keys")}</th>
            <th>{t("x86 账户公钥", "x86 account keys")}</th>
            <th>{t("Orin 主机公钥", "Orin host keys")}</th>
            <th>{t("Orin 账户公钥", "Orin account keys")}</th>
          </tr>
        </thead>
        <tbody>
          {robots.map((robot) => (
            <tr key={`${robot.namespace}/${robot.name}`}>
              <td>{robot.displayName || robot.name}<div className="muted">{robot.name}</div></td>
              <td><code>{robot.address || "—"}</code></td>
              <td>{keys(robot.x86, "host")}</td>
              <td>{keys(robot.x86, "clients")}</td>
              <td>{keys(robot.orin, "host")}</td>
              <td>{keys(robot.orin, "clients")}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <RobotVRHeadsets robots={robots} zh={zh} />
    </section>
  );
}

function RobotVRHeadsets({ robots, zh }: { robots: RobotSSH[]; zh: boolean }) {
  const t = bilingual(zh);
  // Every Orin's adb server offers the same keys (the vendor image's and RLark's site key), so a headset that allows
  // one of them once is trusted on every robot: each key once, by its fingerprint, the one headsets are asked for first.
  const adbKeys = [...new Map(robots.flatMap((robot) => robot.vr?.keys ?? []).map((key) => [key.fingerprint, key])).values()]
    .sort((a, b) => Number(b.role === "prompt") - Number(a.role === "prompt"));
  const prompted = adbKeys.find((key) => key.role === "prompt");
  const headsets = robots.flatMap((robot) => (robot.vr?.headsets ?? []).map((headset) => ({ robot, headset })));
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
                <td>
                  {headset.usb === "unauthorized"
                    ? <>{t("待授权：", "To allow: ")}<code>{prompted?.fingerprint ?? "—"}</code></>
                    : headset.usb === "device"
                      ? t("已信任上面的公钥之一", "Trusts one of the keys above")
                      : <span className="muted">—</span>}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </>
  );
}
