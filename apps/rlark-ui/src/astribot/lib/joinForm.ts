// What the forms that join a machine read from their text fields and say of a refusal.
import { ApiError } from "../../api.js";
import { bilingual } from "../i18n.js";

const sshRefusals: Record<string, string> = {
  Unreachable: "连不上这台机器的 SSH：检查 IP、端口，以及它是否开机、在网上。",
  RelayUnavailable: "直连失败，站点中继不可用；可以改用入网码。",
  RelayRejected: "站点中继拒绝了这台机器的 SSH 连接；可以改用入网码。",
  HostKeyChanged: "机器显示的 SSH 主机密钥与扫描记录不一致。",
  LoginRejected: "账号或密码不对，机器拒绝了登录。",
  NoSudo: "这个账号没有 sudo 权限，换一个能 sudo 的账号。",
  SudoPasswordRejected: "这个账号的 sudo 不接受登录密码。",
  NodeName: "机器的主机名不能直接当节点名，请在“高级”里填一个节点名。",
};

// The Gateway's reason for refusing an SSH join; undefined for any other error.
export function sshJoinFailureReason(error: unknown) {
  return error instanceof ApiError
    ? (error.body as { reason?: string } | undefined)?.reason
    : undefined;
}

// What a refused SSH join says to an administrator, by the Gateway's reason.
export function sshJoinFailure(
  reason: string | undefined,
  error: string,
  zh: boolean,
): string {
  const said = sshRefusals[reason ?? ""];
  return said ? bilingual(zh)(`${said}（${error}）`, error) : error;
}

const filledLines = (text: string) =>
  text.split("\n").map((line) => line.trim()).filter(Boolean);

// One "key=value" per line; blank lines are skipped.
export function parseLabelLines(text: string): {
  labels: Record<string, string>;
  error?: string;
} {
  const labels: Record<string, string> = {};
  for (const line of filledLines(text)) {
    const at = line.indexOf("=");
    if (at <= 0) return { labels, error: line };
    labels[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return { labels };
}

const taintPattern = /^[^:=\s]+(=[^:\s]*)?:(NoSchedule|PreferNoSchedule|NoExecute)$/;

// One "key[=value]:Effect" per line; the taints before the first line that is none, and that line.
export function parseTaintLines(text: string): {
  taints: string[];
  error?: string;
} {
  const lines = filledLines(text);
  const bad = lines.findIndex((line) => !taintPattern.test(line));
  return bad < 0 ? { taints: lines } : { taints: lines.slice(0, bad), error: lines[bad] };
}

// A robot's x86 is named after the robot: node s1u-09-x86 is robot s1u-09.
export const robotIDOfNode = (nodeName: string) =>
  nodeName.trim().replace(/-x86$/, "");

export const robotTaint = "rlark.io/node-category=robot:NoSchedule";
