import { useEffect, useState } from "react";
import { Activity, Box, Camera, RefreshCw, Trash2 } from "lucide-react";
import { robotModelsApi, type RobotModelItem } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { bilingual } from "../i18n";
import { partLabel, type BodyCapabilities } from "../lib/bodyCapabilities";
import "./RobotModels.css";

const referenceTotal = (model: RobotModelItem) => {
  const r = model.references;
  return r.nodeClasses + r.nodes + r.machines + r.nodeAdmissions + r.nodeJoins;
};

const referenceSummary = (model: RobotModelItem, zh: boolean) => {
  const t = bilingual(zh);
  const r = model.references;
  if (referenceTotal(model) === 0) return t("无引用，可删除", "No references, safe to delete");
  return t(
    `引用 · ${r.nodeClasses} 型号类 · ${r.nodes} 节点 · ${r.machines} 机器 · ${r.nodeAdmissions} 入网 · ${r.nodeJoins} 加入记录`,
    `References · ${r.nodeClasses} classes · ${r.nodes} nodes · ${r.machines} machines · ${r.nodeAdmissions} admissions · ${r.nodeJoins} joins`,
  );
};

function CameraCapabilities({ capabilities, zh }: { capabilities: BodyCapabilities; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <section>
      <h3>
        <Camera size={16} aria-hidden="true" />
        {t("相机", "Cameras")}
      </h3>
      <dl className="robot-model-variants">
        {capabilities.variants.map((variant) => (
          <div key={variant.id}>
            <dt>
              <code>{variant.id}</code>
              <small>
                {variant.cameras.length}
                {t(" 路彩色 JPEG", " color JPEG views")}
              </small>
            </dt>
            <dd>
              {variant.cameras.map((camera) => (
                <span key={camera}>{partLabel(camera, zh)}</span>
              ))}
            </dd>
          </div>
        ))}
      </dl>
      <h4>{t("末端与部件端点", "End effectors and component endpoints")}</h4>
      <p>
        {capabilities.endpoints.map((point) => partLabel(point, zh)).join(t("、", ", "))}
      </p>
      <p>
        {t(
          "位置 3 维（XYZ） · 姿态 4 维（四元数 XYZW）",
          "Position 3D (XYZ) · Orientation 4D (XYZW quaternion)",
        )}
      </p>
    </section>
  );
}

function JointCapabilities({
  jointGroups,
  zh,
}: {
  jointGroups: BodyCapabilities["jointGroups"];
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <section>
      <h3>
        <Activity size={16} aria-hidden="true" />
        {t("本体关节", "Body joints")}
      </h3>
      <table className="robot-model-joints">
        <thead>
          <tr>
            <th scope="col">{t("部件", "Component")}</th>
            <th scope="col">{t("维度", "Dimensions")}</th>
            <th scope="col">{t("位置 / 速度", "Position / velocity")}</th>
          </tr>
        </thead>
        <tbody>
          {jointGroups.map((group) => (
            <tr key={group.id}>
              <th scope="row">{partLabel(group.id, zh)}</th>
              <td>{group.dimensions}</td>
              <td>
                {group.positionUnit && group.velocityUnit
                  ? `${group.positionUnit} / ${group.velocityUnit}`
                  : t("驱动原始值", "Raw driver values")}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

function RobotModelCard({
  model,
  busy,
  zh,
  onRemove,
}: {
  model: RobotModelItem;
  busy: boolean;
  zh: boolean;
  onRemove: () => void;
}) {
  const t = bilingual(zh);
  const guarded = referenceTotal(model) > 0;
  const deleteTitle = guarded
    ? t("有引用的型号不能删除", "Referenced models cannot be deleted")
    : t("删除", "Delete");

  return (
    <article className="robot-model-card">
      <header className="robot-model-header">
        <span className="robot-model-icon">
          <Box size={20} aria-hidden="true" />
        </span>
        <div className="robot-model-identity">
          <h2>{model.displayName || model.name}</h2>
          <small>
            {model.vendor ? `${model.vendor} · ` : ""}
            <code>{model.name}</code>
          </small>
        </div>
        <span className="robot-model-references">{referenceSummary(model, zh)}</span>
        <button
          type="button"
          className="robot-model-delete"
          title={deleteTitle}
          disabled={guarded || busy}
          onClick={onRemove}
        >
          {busy ? "…" : <Trash2 size={15} />}
        </button>
      </header>
      {model.capabilities && (
        <div className="robot-model-capabilities">
          <CameraCapabilities capabilities={model.capabilities} zh={zh} />
          <JointCapabilities jointGroups={model.capabilities.jointGroups} zh={zh} />
        </div>
      )}
    </article>
  );
}

function useRobotModels(zh: boolean) {
  const t = bilingual(zh);
  const [models, setModels] = useState<RobotModelItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");

  const refresh = async (signal?: AbortSignal) => {
    setLoading(true);
    try {
      const { items } = await robotModelsApi.list(signal);
      setModels(items);
      setError("");
    } catch (reason) {
      if (signal?.aborted) return;
      setError((reason as Error).message);
    }
    setLoading(false);
  };

  useEffect(() => {
    const controller = new AbortController();
    void refresh(controller.signal);
    return () => controller.abort();
  }, []);

  const remove = async (model: RobotModelItem) => {
    const prompt = t(
      `删除型号 ${model.name}？\n\n该操作不可撤销。`,
      `Delete model ${model.name}?\n\nThis cannot be undone.`,
    );
    if (!(await confirmInPage(prompt, t("删除", "Delete"), zh))) return;
    setBusy(model.name);
    setError("");
    try {
      await robotModelsApi.delete(model.name);
      setModels((current) => current.filter((entry) => entry.name !== model.name));
    } catch (reason) {
      setError((reason as Error).message);
    }
    setBusy("");
  };

  return { models, loading, error, busy, refresh, remove };
}

function PageHeader({
  zh,
  navigate,
  onRefresh,
}: {
  zh: boolean;
  navigate: (id: string, sub?: string) => void;
  onRefresh: () => void;
}) {
  const t = bilingual(zh);
  return (
    <header className="page-header">
      <div>
        <h1>{t("机器人型号目录", "Robot model catalog")}</h1>
        <p>
          {t(
            "型号在这里只做展示与删除；新增由后台 apply 维护。入网流程与节点上报按这里的型号 ID 对齐。",
            "Models are listed and deleted here; new models are applied on the backend. Join flows and node reports align on these model IDs.",
          )}
        </p>
      </div>
      <div className="page-actions">
        <button type="button" className="secondary-button" onClick={onRefresh}>
          <RefreshCw size={15} />
          {t("刷新", "Refresh")}
        </button>
        <button
          type="button"
          className="secondary-button"
          onClick={() => navigate("stations", "network")}
        >
          {t("扫描设置", "Discovery settings")}
        </button>
        <button
          type="button"
          className="secondary-button"
          onClick={() => navigate("stations")}
        >
          {t("返回站点", "Back to stations")}
        </button>
      </div>
    </header>
  );
}

export function RobotModelsPage({
  zh,
  navigate,
}: {
  zh: boolean;
  navigate: (id: string, sub?: string) => void;
}) {
  const t = bilingual(zh);
  const { models, loading, error, busy, refresh, remove } = useRobotModels(zh);
  const empty = !loading && !error && models.length === 0;

  return (
    <section className="table-page robot-models-page">
      <PageHeader zh={zh} navigate={navigate} onRefresh={() => void refresh()} />
      {error && (
        <p className="error-message" role="alert">
          {error}
        </p>
      )}
      {loading && (
        <p className="muted" role="status">
          {t("加载中…", "Loading…")}
        </p>
      )}
      {empty && <p className="muted">{t("目录为空。", "The catalog is empty.")}</p>}
      {!loading && models.length > 0 && (
        <div className="robot-model-grid">
          {models.map((model) => (
            <RobotModelCard
              key={model.name}
              model={model}
              busy={busy === model.name}
              zh={zh}
              onRemove={() => void remove(model)}
            />
          ))}
        </div>
      )}
    </section>
  );
}
