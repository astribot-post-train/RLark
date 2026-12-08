import { useEffect, useState } from "react";
import { robotSSHApi, type RobotSSH, type RobotSSHKeys as Keys } from "../api.js";
import { CopyButton } from "./CopyButton.js";
import "./robotSSHKeys.css";

// The robots' half of the SSH key page: every key above logs in to each robot's x86 and Orin (the Addon s1u-robot
// places them), and each robot's own keys are listed here, with the ssh_config and known_hosts that reach and trust
// them all. Shown to operators only: the request is refused to others, and then nothing is shown.
export function RobotSSHKeys({ zh }: { zh: boolean }) {
  const [robots, setRobots] = useState<RobotSSH[] | null>(null);
  const [texts, setTexts] = useState({ ssh_config: "", known_hosts: "" });

  useEffect(() => {
    const controller = new AbortController();
    Promise.all([robotSSHApi.list(controller.signal), robotSSHApi.text("ssh_config", controller.signal),
      robotSSHApi.text("known_hosts", controller.signal)])
      .then(([list, sshConfig, knownHosts]) => {
        setRobots(list.items);
        setTexts({ ssh_config: sshConfig, known_hosts: knownHosts });
      })
      .catch(() => undefined);
    return () => controller.abort();
  }, []);

  if (robots === null) return null;
  const keys = (computer: Keys | null, kind: "host" | "clients") =>
    computer === null ? <span className="muted">{zh ? "未上报" : "not published"}</span> :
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
          <strong>{zh ? "机器人公钥" : "Robot keys"}</strong>
          <small>
            {zh
              ? "上面每一把公钥都能登录每台机器人的 x86 和 Orin（s1u-robot 放到 astribot 账户）。把 ssh_config 和 known_hosts 存到开发机上：ssh <节点名> 进 x86，ssh <节点名>-orin 经 x86 进 Orin。"
              : "Every key above logs in to each robot's x86 and Orin (s1u-robot places it for the astribot account). Save the ssh_config and known_hosts on your machine: ssh <node> for the x86, ssh <node>-orin for the Orin through it."}
          </small>
        </div>
        <span className="robot-ssh-actions">
          <CopyButton value={texts.ssh_config} zh={zh} label={zh ? "复制 ssh_config" : "Copy ssh_config"} />
          <CopyButton value={texts.known_hosts} zh={zh} label={zh ? "复制 known_hosts" : "Copy known_hosts"} />
        </span>
      </div>
      <table>
        <thead>
          <tr>
            <th>{zh ? "机器人" : "Robot"}</th>
            <th>{zh ? "x86 地址" : "x86 address"}</th>
            <th>{zh ? "x86 主机公钥" : "x86 host keys"}</th>
            <th>{zh ? "x86 账户公钥" : "x86 account keys"}</th>
            <th>{zh ? "Orin 主机公钥" : "Orin host keys"}</th>
            <th>{zh ? "Orin 账户公钥" : "Orin account keys"}</th>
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
    </section>
  );
}
