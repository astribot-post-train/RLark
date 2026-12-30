import { useEffect, useState } from "react";
import { Box } from "lucide-react";
import { CopyButton } from "../components/CopyButton";
import { imageReferenceTag } from "../lib/imageReferenceTag";
import { stationsApi, type StationRunningImage } from "../api";
import { bilingual } from "../i18n";
import { shortImageRef } from "./StationDetailPanel";

type Snapshot =
  | { state: "loading" | "unavailable" }
  | { state: "ready"; items: StationRunningImage[] };
type NodeIdentity = { name: string; clusterID: string; uid: string };

export function StationRunningImages({ zh, ...node }: NodeIdentity & { zh: boolean }) {
  const t = bilingual(zh);
  const [open, setOpen] = useState(false);
  return (
    <details
      className="station-running-images"
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary>
        <Box size={14} aria-hidden="true" />
        {t("运行中的容器镜像", "Running container images")}
      </summary>
      {open &&
        (node.clusterID ? (
          <RunningImageSnapshot
            key={JSON.stringify([node.clusterID, node.name, node.uid])}
            {...node}
            zh={zh}
          />
        ) : (
          <p className="station-detail-note">
            {t("无法确认节点所属集群。", "The node’s cluster could not be resolved.")}
          </p>
        ))}
    </details>
  );
}

function RunningImageSnapshot({ name, clusterID, uid, zh }: NodeIdentity & { zh: boolean }) {
  const t = bilingual(zh);
  const [snapshot, setSnapshot] = useState<Snapshot>({ state: "loading" });
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const show = (next: Snapshot) => {
      if (!controller.signal.aborted) setSnapshot(next);
    };
    void stationsApi.runningImages(name, clusterID, uid, controller.signal).then(
      ({ items }) => show({ state: "ready", items }),
      () => show({ state: "unavailable" }),
    );
    return () => controller.abort();
  }, [name, clusterID, uid, revision]);

  const refresh = () => {
    setSnapshot({ state: "loading" });
    setRevision((value) => value + 1);
  };
  return (
    <>
      <div className="station-images-toolbar">
        <p className="station-detail-note">
          {t("来自 Kubernetes 容器状态。", "Reported by Kubernetes container status.")}
        </p>
        <button
          type="button"
          className="secondary-button"
          onClick={refresh}
          disabled={snapshot.state === "loading"}
        >
          {snapshot.state === "unavailable" ? t("重试", "Retry") : t("刷新", "Refresh")}
        </button>
      </div>
      {snapshot.state === "loading" && (
        <p className="station-detail-note" role="status">
          {t("正在读取运行中的容器…", "Loading running containers…")}
        </p>
      )}
      {snapshot.state === "unavailable" && (
        <p className="station-detail-note" role="alert">
          {t(
            "暂时无法读取镜像，请确认节点在线后重试。",
            "Images are unavailable. Verify the node is online and try again.",
          )}
        </p>
      )}
      {snapshot.state === "ready" && <RunningImageTable items={snapshot.items} zh={zh} />}
    </>
  );
}

function ShortCopyValue({ value, zh }: { value?: string; zh: boolean }) {
  if (!value) return <strong>—</strong>;
  return (
    <span className="station-copy-value">
      <code className="inline-code" title={value}>
        {shortImageRef(value)}
      </code>
      <CopyButton value={value} zh={zh} iconOnly />
    </span>
  );
}

function RunningImageTable({ items, zh }: { items: StationRunningImage[]; zh: boolean }) {
  const t = bilingual(zh);
  if (items.length === 0) {
    return (
      <p className="station-detail-note">
        {t("当前没有上报运行中的容器。", "No running containers were reported.")}
      </p>
    );
  }
  return (
    <div className="station-images-table-wrap">
      <table className="station-images-table">
        <thead>
          <tr>
            <th scope="col">Pod / {t("容器", "Container")}</th>
            <th scope="col">{t("镜像", "Image")}</th>
            <th scope="col">{t("标签", "Tag")}</th>
            <th scope="col">{t("运行时镜像 ID", "Runtime image ID")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((item) => (
            <tr key={`${item.namespace}/${item.pod}/${item.container}`}>
              <td>
                <strong>{item.container}</strong>
                <small>
                  {item.namespace}/{item.pod}
                </small>
              </td>
              <td>
                <ShortCopyValue value={item.image} zh={zh} />
              </td>
              <td>{imageReferenceTag(item.image) ?? "—"}</td>
              <td>
                <ShortCopyValue value={item.imageID} zh={zh} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
