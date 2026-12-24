import { useCallback, useState } from "react";
import { KeyRound, RefreshCw, ShieldCheck, Terminal } from "lucide-react";
import { useAutoRefresh } from "../../hooks";
import { machinesApi, nodeAdmissionsApi, robotModelsApi, type RobotModelItem } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { joinCodeRequest, newJoinCodeForm, readJoinCodeForm, type JoinCodeForm } from "../lib/joinCodeForm";
import type { NodeClasses } from "../lib/nodeClass";
import type { IssuedNodeAdmission, NodeAdmission } from "../lib/siteNodeDisplay";
import { JoinCodeAdvanced } from "./JoinCodeAdvanced";
import { JoinCodeFields } from "./JoinCodeFields";
import { JoinCodeRecords } from "./JoinCodeRecords";
import { IssuedJoinCode, MethodGuide } from "./JoinMethodShared";

// The robot models and NodeClasses a robot is chosen from.
function useRobotProfiles() {
  const [models, setModels] = useState<RobotModelItem[]>([]);
  const [classes, setClasses] = useState<NodeClasses>({});
  const [error, setError] = useState("");
  const refresh = useCallback(async () => {
    try {
      const [modelList, machineList] = await Promise.all([robotModelsApi.list(), machinesApi.list()]);
      setModels(modelList.items);
      setClasses(machineList.classes);
      setError("");
    } catch (reason) {
      setError((reason as Error).message);
    }
  }, []);
  useAutoRefresh(refresh, 10000);
  return { models, classes, error };
}

// The form with what is still missing from it, the code it issued and the cluster's recent codes.
function useJoinCode(clusterID: string, reissued?: IssuedNodeAdmission) {
  const [form, setForm] = useState(newJoinCodeForm);
  const { pending, error, run } = useAction();
  const [issued, setIssued] = useState(reissued);
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const profiles = useRobotProfiles();

  const refreshAdmissions = useCallback(async () => {
    const result = await nodeAdmissionsApi.list(clusterID);
    setAdmissions(result.items.filter((admission) => !admission.ssh_login));
  }, [clusterID]);
  useAutoRefresh(refreshAdmissions, 10000, [clusterID]);

  const facts = readJoinCodeForm(form, profiles.classes);
  const { robot, model, labels, taints } = facts;
  const named = Boolean(form.nodeName.trim());
  const robotProfileMissing = robot && (!model || !form.nodeClass);
  return {
    form,
    update: (patch: Partial<JoinCodeForm>) => setForm((current) => ({ ...current, ...patch })),
    facts,
    profiles,
    pending,
    error,
    issued,
    admissions,
    askForProfile: robotProfileMissing && named,
    ready: Boolean(clusterID) && named && !robotProfileMissing && !labels.error && !taints.error,
    submit: () =>
      run(async () => {
        setIssued(await nodeAdmissionsApi.issue(joinCodeRequest(clusterID, form, facts)));
        await refreshAdmissions();
      }),
  };
}

export function JoinCode({
  zh,
  clusterID,
  reissued,
}: {
  zh: boolean;
  clusterID: string;
  reissued?: IssuedNodeAdmission;
}) {
  const t = bilingual(zh);
  const joinCode = useJoinCode(clusterID, reissued);
  const { admissions, facts } = joinCode;
  return (
    <section className="join-method-panel astribot-panel-card">
      <header className="join-method-head">
        <div>
          <h3>{t("入网码", "Join code")}</h3>
          <p>
            {t(
              "为机器人或普通 Linux 服务器生成一次性入网码，在目标机执行命令。",
              "Generate a one-time join code for a robot or a Linux server and run the command on the target machine.",
            )}
          </p>
        </div>
      </header>
      <div className="join-method-body">
        <div className="join-method-layout">
          <IssueForm joinCode={joinCode} zh={zh} />
          <JoinCodeGuide robot={facts.robot} zh={zh} />
        </div>
        {admissions.length > 0 && <JoinCodeRecords admissions={admissions} zh={zh} />}
      </div>
    </section>
  );
}

function IssueForm({ joinCode, zh }: { joinCode: ReturnType<typeof useJoinCode>; zh: boolean }) {
  const t = bilingual(zh);
  const { form, facts, profiles, update, pending, error, issued } = joinCode;
  return (
    <form
      className="join-method-form"
      onSubmit={(event) => {
        event.preventDefault();
        void joinCode.submit();
      }}
    >
      <JoinCodeFields
        form={form}
        facts={facts}
        models={profiles.models}
        classes={profiles.classes}
        zh={zh}
        onChange={update}
      />
      <JoinCodeAdvanced form={form} facts={facts} zh={zh} onChange={update} />
      {error && <div className="cert-error" role="alert">{error}</div>}
      {facts.robot && profiles.error && (
        <div className="cert-error" role="alert">
          {t(
            `机器人型号和配置读取失败：${profiles.error}`,
            `Could not load robot models and profiles: ${profiles.error}`,
          )}
        </div>
      )}
      <div className="join-method-actions">
        {joinCode.askForProfile && (
          <span className="join-method-submit-hint">
            {t("发码前请选择机器人型号和配置", "Choose a robot model and profile before issuing a code")}
          </span>
        )}
        <button type="submit" className="primary-button" disabled={pending || !joinCode.ready}>
          {pending ? t("发码中…", "Issuing…") : t("发入网码", "Issue code")}
        </button>
      </div>
      {issued && <IssuedJoinCode key={issued.code} issued={issued} zh={zh} />}
    </form>
  );
}

function JoinCodeGuide({ robot, zh }: { robot: boolean; zh: boolean }) {
  const t = bilingual(zh);
  const notes = [
    { icon: <KeyRound size={14} />, text: t("RLark 只保存入网码的哈希。", "Only the code's hash is kept.") },
    {
      icon: <RefreshCw size={14} />,
      text: t("同名节点再发码会替换原来的入网记录。", "A new code for a node replaces its admission."),
    },
    {
      icon: <Terminal size={14} />,
      text: t(
        "等待使用不代表已入网；执行命令后才开始。",
        "Waiting does not mean joined; the join starts after the command runs.",
      ),
    },
  ];
  if (!robot) {
    notes.push({
      icon: <ShieldCheck size={14} />,
      text: t(
        "目标机需要能够访问 Station API，并能使用 sudo 执行安装命令。",
        "The target machine must be able to reach the Station API and run the installer with sudo.",
      ),
    });
  }
  return (
    <MethodGuide
      zh={zh}
      steps={[
        t("生成一次性入网码", "Generate a one-time code"),
        t("在机器上执行一行命令", "Run one command on the machine"),
        t("节点 Ready 并登记到 RLark", "Node Ready and known to RLark"),
      ]}
      notes={notes}
    />
  );
}
