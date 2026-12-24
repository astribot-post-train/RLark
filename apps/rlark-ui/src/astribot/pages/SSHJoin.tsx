import { useCallback, useEffect, useRef, useState } from "react";
import { KeyRound, Plus, ShieldCheck, Terminal } from "lucide-react";
import { useAutoRefresh } from "../../hooks";
import { nodeJoinsApi } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { NodeJoin, NodeJoinTarget } from "../lib/nodeJoin";
import { MethodGuide } from "./JoinMethodShared";
import { SSHJoinForm } from "./SSHJoinForm";
import { SSHJoinRecords } from "./SSHJoinRecords";

function SSHJoinGuide({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <MethodGuide
      zh={zh}
      steps={[
        t("登录并预检 x86", "Log in and pre-check the computer"),
        t("安装组件、建立隧道", "Install components and bring up the tunnel"),
        t("节点 Ready 并登记到 RLark", "Node Ready and known to RLark"),
      ]}
      notes={[
        {
          icon: <KeyRound size={14} />,
          text: t(
            "密码只用于这次 SSH 入网，不保存。",
            "The password is used by this join only and kept nowhere.",
          ),
        },
        {
          icon: <ShieldCheck size={14} />,
          text: t("首次连接会记录主机指纹。", "The host key is recorded on first connect."),
        },
        {
          icon: <Terminal size={14} />,
          text: t(
            "分步入网；离开页面后服务端继续。",
            "Joins in stages and continues on the server when this page is left.",
          ),
        },
        {
          icon: <Plus size={14} />,
          text: t(
            "提交后机器出现在列表的“手动添加”里。",
            "The machine appears under Manual in the list after submission.",
          ),
        },
      ]}
    />
  );
}

// What failed, and what the last clear took away.
function JoinMessages({
  error,
  pollError,
  cleared,
  zh,
}: {
  error: string;
  pollError: string;
  cleared: string[];
  zh: boolean;
}) {
  return (
    <>
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      {pollError && (
        <div className="cert-error" role="status">
          {bilingual(zh)(`读不到入网记录：${pollError}`, `The joins cannot be read: ${pollError}`)}
        </div>
      )}
      {cleared.length > 0 && (
        <ol className="provision-cleared">
          {cleared.map((step) => (
            <li key={step}>{step}</li>
          ))}
        </ol>
      )}
    </>
  );
}

// The cluster's SSH joins, polled, and the one that is open.
function useSSHJoins(clusterID: string, initial?: string, selectedOperation?: { record: string }) {
  const [pollError, setPollError] = useState("");
  const [joins, setJoins] = useState<NodeJoin[]>([]);
  const [selected, setSelected] = useState(initial ?? "");
  // Once a record was opened or closed by hand, a poll no longer opens the running one.
  const chosen = useRef(Boolean(initial));

  const choose = (record: string) => {
    chosen.current = true;
    setSelected(record);
  };

  useEffect(() => {
    if (!selectedOperation) return;
    chosen.current = true;
    setSelected(selectedOperation.record);
  }, [selectedOperation]);

  const refresh = useCallback(async () => {
    try {
      const list = await nodeJoinsApi.list(clusterID);
      setJoins(list);
      setPollError("");
      if (!chosen.current) {
        chosen.current = true;
        setSelected(list.find((j) => j.status?.phase === "Running")?.metadata?.name ?? "");
      }
    } catch (reason) {
      setPollError((reason as Error).message);
    }
  }, [clusterID]);
  useAutoRefresh(refresh, 3000, [refresh]);

  return { joins, pollError, selected, choose, refresh };
}

export function SSHJoin({
  zh,
  clusterID,
  initial,
  selectedOperation,
  prefill,
}: {
  zh: boolean;
  clusterID: string;
  initial?: string;
  // The record opened from the lists: a new object on each click, so opening the same one again shows it again.
  selectedOperation?: { record: string };
  prefill?: NodeJoinTarget;
}) {
  const t = bilingual(zh);
  const { pending, error, run } = useAction();
  const { joins, pollError, selected, choose, refresh } = useSSHJoins(
    clusterID,
    initial,
    selectedOperation,
  );
  const [cleared, setCleared] = useState<string[]>([]);

  return (
    <section className="join-method-panel astribot-panel-card">
      <header className="join-method-head">
        <div>
          <h3>{t("SSH 入网", "SSH join")}</h3>
          <p>
            {t(
              "提供地址和 SSH 凭据，由 RLark 远程完成入网。支持 S1U 机器人、普通电脑和 GPU 服务器。",
              "Provide an address and SSH credentials for RLark to join remotely. Works for S1U robots, ordinary computers and GPU servers.",
            )}
          </p>
        </div>
      </header>
      <div className="join-method-body">
        <div className="join-method-layout">
          <SSHJoinForm
            zh={zh}
            clusterID={clusterID}
            prefill={prefill}
            pending={pending}
            run={run}
            onSubmit={() => setCleared([])}
            onStarted={async (record) => {
              choose(record);
              await refresh();
            }}
          >
            <JoinMessages error={error} pollError={pollError} cleared={cleared} zh={zh} />
          </SSHJoinForm>
          <SSHJoinGuide zh={zh} />
        </div>
        <SSHJoinRecords
          joins={joins}
          selected={selected}
          pending={pending}
          zh={zh}
          run={run}
          onSelect={choose}
          onCleared={(steps) => {
            setCleared(steps);
            choose("");
          }}
          onRefresh={refresh}
        />
      </div>
    </section>
  );
}
