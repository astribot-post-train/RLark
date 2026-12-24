import { useState } from "react";
import { Pencil } from "lucide-react";
import type { CRDNode } from "../../types";
import { displayNameApi } from "../api";
import { bilingual } from "../i18n";
import { displayNameError, displayNameFailure, displayNameMessage } from "../lib/displayName";
import { NodeName } from "./NodeName";
import "./nodeDisplayNameEditor.css";

type EditorProps = {
  node: CRDNode;
  zh: boolean;
  onSaved: (node: CRDNode) => void;
};

function DisplayNameForm({ node, zh, onSaved, onClose }: EditorProps & { onClose: () => void }) {
  const t = bilingual(zh);
  const { name, namespace = "" } = node.metadata;
  const shown = node.spec.displayName ?? "";
  const [draft, setDraft] = useState(shown);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const save = async () => {
    const trimmed = draft.trim();
    if (trimmed === shown) return onClose();
    const invalid = displayNameError(trimmed, "", []);
    if (invalid) return setError(displayNameMessage(invalid, "node", zh));
    setSaving(true);
    try {
      onSaved(await displayNameApi.node(name, namespace, trimmed));
      onClose();
    } catch (reason) {
      setError(displayNameFailure(reason, "node", zh));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="node-name-edit">
      <div className="job-name-edit">
        <input
          value={draft}
          maxLength={64}
          autoFocus
          disabled={saving}
          placeholder={name}
          onChange={(event) => setDraft(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter") void save();
            else if (event.key === "Escape") onClose();
          }}
        />
        {saving && <span className="job-name-saving">...</span>}
      </div>
      <small className="muted">
        {t(
          `节点名 ${name}（Kubernetes 名，调度用，不变）；留空则显示节点名。回车保存，Esc 取消`,
          `Node name ${name} (the Kubernetes name, used for scheduling, never changes); leave empty to show it. Enter saves, Esc cancels`,
        )}
      </small>
      {error && <span className="job-name-edit-error">{error}</span>}
    </div>
  );
}

export function NodeDisplayNameEditor(props: EditorProps) {
  const [editing, setEditing] = useState(false);
  if (editing) return <DisplayNameForm {...props} onClose={() => setEditing(false)} />;

  const editLabel = bilingual(props.zh)("修改显示名", "Edit display name");
  return (
    <h3 className="job-title-row">
      <NodeName node={props.node} />
      <button
        type="button"
        className="job-title-edit-btn"
        onClick={() => setEditing(true)}
        title={editLabel}
        aria-label={editLabel}
      >
        <Pencil size={16} />
      </button>
    </h3>
  );
}
