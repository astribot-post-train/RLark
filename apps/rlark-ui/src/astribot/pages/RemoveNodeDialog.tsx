import { useEffect, useRef, type ReactNode, type Ref } from "react";
import { LoaderCircle, Trash2 } from "lucide-react";
import type { CRDNode } from "../../types";
import { NodeDialog } from "../components/NodeDialog";
import { NodeName } from "../components/NodeName";
import { useRemovalProgress, type RemovalEntry } from "../components/removalProgressContext";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { removalIsActive, removalStageLabel } from "../lib/nodeRemoval";
import { NodePhaseBadge, RemovalImpact } from "./RemoveNodeImpact";
import { useRemovalPreflight, type RemovalTarget } from "./useRemovalPreflight";
import "./RemoveNodeDialog.css";

// Focuses the element while the dialog is open, then what had the focus before.
function useInitialFocus<T extends HTMLElement>() {
  const initial = useRef<T>(null);
  useEffect(() => {
    const previouslyFocused =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    initial.current?.focus();
    return () => previouslyFocused?.focus();
  }, []);
  return initial;
}

function PreflightLoading({ zh }: { zh: boolean }) {
  return (
    <div className="remove-node-loading" role="status">
      <LoaderCircle size={17} className="remove-node-spinner" />
      {bilingual(zh)("正在读取节点和删除影响…", "Loading node and removal details…")}
    </div>
  );
}

function RemovalError({
  title,
  message,
  children,
}: {
  title: string;
  message: string;
  children?: ReactNode;
}) {
  return (
    <div className="remove-node-error" role="alert">
      <strong>
        {title}
        <span>{message}</span>
      </strong>
      {children}
    </div>
  );
}

function ActiveRemoval({
  entry,
  zh,
  onViewProgress,
}: {
  entry: RemovalEntry;
  zh: boolean;
  onViewProgress: () => void;
}) {
  const t = bilingual(zh);
  const stage = entry.operation?.status?.stage;
  return (
    <section className="remove-node-active" aria-live="polite">
      <span className="remove-node-active-icon">
        <LoaderCircle size={18} />
      </span>
      <div>
        <strong>{t("已在删除中", "Already being removed")}</strong>
        <span>
          {stage ? removalStageLabel(stage, zh) : t("等待控制器", "Waiting for controller")}
        </span>
      </div>
      <button type="button" className="secondary-button" onClick={onViewProgress}>
        {t("查看进度", "View progress")}
      </button>
    </section>
  );
}

function RemoveNodeFooter({
  active,
  pending,
  cancelRef,
  zh,
  onClose,
  onConfirm,
}: {
  active: boolean;
  pending: boolean;
  cancelRef: Ref<HTMLButtonElement>;
  zh: boolean;
  onClose: () => void;
  // Missing while there is nothing to confirm yet.
  onConfirm?: () => void;
}) {
  const t = bilingual(zh);
  return (
    <footer className="remove-node-footer">
      <p>
        {t(
          "删除会在服务端继续；关闭后可在任务中心查看进度。",
          "Removal continues on the server. Close this dialog any time and follow progress in the task center.",
        )}
      </p>
      <div className="remove-node-actions">
        <button
          ref={cancelRef}
          type="button"
          className="secondary-button"
          onClick={onClose}
          disabled={pending}
        >
          {active ? t("关闭", "Close") : t("取消", "Cancel")}
        </button>
        {!active && (
          <button
            type="button"
            className="remove-node-confirm"
            onClick={onConfirm}
            disabled={!onConfirm || pending}
          >
            <Trash2 size={15} />
            {pending ? t("提交中…", "Submitting…") : t("确认删除节点", "Remove node")}
          </button>
        )}
      </div>
    </footer>
  );
}

// Asks for the removal of the target. There is no submit before the target was read, or while a removal of the node
// already runs (active).
function useRemovalRequest(target: RemovalTarget | null, nodeName: string, onSent: () => void) {
  const { pending, error, run } = useAction();
  const { entryFor, start, openDrawer } = useRemovalProgress();
  const entry = target ? entryFor(target.cluster.id, nodeName) : undefined;
  const active = entry && (!entry.operation || removalIsActive(entry.operation)) ? entry : undefined;
  const submit =
    target && !active
      ? () =>
          void run(async () => {
            await start({ clusterID: target.cluster.id, nodeName, nodeUID: target.nodeUID });
            onSent();
          })
      : undefined;
  return { pending, error, active, submit, openDrawer };
}

function DialogBody({
  node,
  preflight: { target, loading, error, retry },
  removal,
  zh,
  onClose,
}: {
  node: CRDNode;
  preflight: ReturnType<typeof useRemovalPreflight>;
  removal: ReturnType<typeof useRemovalRequest>;
  zh: boolean;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  const { active, pending } = removal;
  return (
    <div className="modal-body astribot-node-dialog-body remove-node-body">
      {loading && <PreflightLoading zh={zh} />}
      {error && (
        <RemovalError title={t("无法完成删除预检", "Removal preflight failed")} message={error}>
          <button type="button" className="secondary-button" onClick={retry} disabled={pending}>
            {t("重试预检", "Retry preflight")}
          </button>
        </RemovalError>
      )}
      {target && active && (
        <ActiveRemoval
          entry={active}
          zh={zh}
          onViewProgress={() => {
            removal.openDrawer(target.cluster.id, node.metadata.name);
            onClose();
          }}
        />
      )}
      {removal.error && (
        <RemovalError
          title={t("提交删除请求失败", "Could not submit removal")}
          message={removal.error}
        />
      )}
      {target && !active && <RemovalImpact node={node} target={target} zh={zh} />}
    </div>
  );
}

// Confirms a node's removal: what it touches is read first, and nothing is sent before that read succeeded.
export function RemoveNodeDialog({
  zh,
  node,
  onClose,
}: {
  zh: boolean;
  node: CRDNode;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  const preflight = useRemovalPreflight(node, zh);
  const removal = useRemovalRequest(preflight.target, node.metadata.name, onClose);
  const { pending, active } = removal;
  const cancelRef = useInitialFocus<HTMLButtonElement>();
  const clusterName = preflight.target?.cluster.name;

  return (
    <NodeDialog
      name="remove-node"
      icon={<Trash2 size={19} aria-hidden="true" />}
      eyebrow={t("删除节点", "Remove node")}
      title={
        <>
          {t("删除 ", "Remove ")}
          <NodeName node={node} />
        </>
      }
      subtitle={
        clusterName !== undefined && (
          <div className="remove-node-subtitle">
            <NodePhaseBadge node={node} zh={zh} />
            <span title={clusterName}>{clusterName}</span>
          </div>
        )
      }
      description={t("请核对节点身份和删除影响。", "Review the node identity and removal impact.")}
      pending={pending}
      busy={preflight.loading || pending}
      backdropCloses
      zh={zh}
      onClose={onClose}
    >
      <DialogBody node={node} preflight={preflight} removal={removal} zh={zh} onClose={onClose} />
      <RemoveNodeFooter
        active={Boolean(active)}
        pending={pending}
        cancelRef={cancelRef}
        zh={zh}
        onClose={onClose}
        onConfirm={removal.submit}
      />
    </NodeDialog>
  );
}
