import { useEffect, useState } from "react";
import type { ApiError } from "../../api.js";
import { robotSSHApi, type RobotSSH } from "../api.js";
import { bilingual } from "../i18n.js";
import { CopyButton } from "./CopyButton.js";
import { RobotVRHeadsets } from "./RobotVRHeadsets.js";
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
      <RobotKeyTable robots={robots} zh={zh} />
      <RobotVRHeadsets robots={robots} zh={zh} />
    </section>
  );
}

function RobotKeyTable({ robots, zh }: { robots: RobotSSH[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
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
            <td><PublishedKeys keys={robot.x86?.host} zh={zh} /></td>
            <td><PublishedKeys keys={robot.x86?.clients} zh={zh} /></td>
            <td><PublishedKeys keys={robot.orin?.host} zh={zh} /></td>
            <td><PublishedKeys keys={robot.orin?.clients} zh={zh} /></td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

// One computer's host or account keys; undefined where the computer has published nothing.
function PublishedKeys({ keys, zh }: { keys?: string[]; zh: boolean }) {
  if (!keys) return <span className="muted">{bilingual(zh)("未上报", "not published")}</span>;
  if (keys.length === 0) return <span className="muted">—</span>;
  return keys.map((key) => (
    <div key={key} className="robot-ssh-key">
      <code title={key}>{key}</code>
      <CopyButton value={key} zh={zh} iconOnly />
    </div>
  ));
}
