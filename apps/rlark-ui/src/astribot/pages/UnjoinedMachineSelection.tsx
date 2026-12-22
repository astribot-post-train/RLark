import { KeyRound, Terminal } from "lucide-react";
import { bilingual } from "../i18n";
import type { JoinMethod } from "./JoinMethodShared";

export type SetTicked = (update: string[] | ((current: string[]) => string[])) => void;

export function MachineColumnHeads({
  zh,
  joinable,
  ticked,
  setTicked,
}: {
  zh: boolean;
  // The names of the listed machines that can join.
  joinable: string[];
  ticked: string[];
  setTicked: SetTicked;
}) {
  const t = bilingual(zh);
  const selectAll = t("全选可加入的扫描机器", "Select all joinable scanned machines");
  return (
    <div className="join-machine-columns">
      <label className="join-select-all" title={selectAll}>
        <input
          type="checkbox"
          aria-label={selectAll}
          checked={joinable.length > 0 && joinable.every((name) => ticked.includes(name))}
          disabled={joinable.length === 0}
          onChange={(event) =>
            setTicked((cur) =>
              event.target.checked
                ? [...new Set([...cur, ...joinable])]
                : cur.filter((name) => !joinable.includes(name)),
            )
          }
        />
      </label>
      <span>{t("机器", "Machine")}</span>
      <span>{t("位置", "Location")}</span>
      <span>{t("可达性", "Reachability")}</span>
      <span>{t("状态", "State")}</span>
      <span className="join-col-action">{t("操作", "Action")}</span>
    </div>
  );
}

export function NoJoinableNotice({
  zh,
  onUseMethod,
}: {
  zh: boolean;
  onUseMethod: (method: JoinMethod) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="join-no-selectable" role="status">
      <div>
        <strong>{t("当前没有可加入的机器", "No machine can join right now")}</strong>
        <small>
          {t(
            "先看机器行里的具体原因；检查网络或机型口令后刷新，也可以直接改用其他方式。",
            "Check the reason on the machine; fix its network or class password and refresh, or use another method.",
          )}
        </small>
      </div>
      <div className="join-no-selectable-actions">
        <button type="button" className="secondary-button" onClick={() => onUseMethod("ssh")}>
          <Terminal size={14} />
          {t("改用 SSH 入网", "Use SSH join")}
        </button>
        <button type="button" className="secondary-button" onClick={() => onUseMethod("code")}>
          <KeyRound size={14} />
          {t("生成入网码", "Use a join code")}
        </button>
      </div>
    </div>
  );
}

export function MachineSelectionBar({
  zh,
  count,
  joinDisabled,
  onClear,
  onJoin,
}: {
  zh: boolean;
  count: number;
  joinDisabled: boolean;
  onClear: () => void;
  onJoin: () => void;
}) {
  const t = bilingual(zh);
  const some = count > 0;
  return (
    <footer className={`join-selection-bar${some ? " is-floating" : ""}`}>
      <div>
        <strong>
          {some
            ? t(`已选 ${count} 台`, `${count} selected`)
            : t(
                "勾选多台可批量加入，或直接点击行尾「加入」",
                "Tick machines for batch join, or click Join on a row",
              )}
        </strong>
        {some && (
          <button type="button" className="table-action-button" onClick={onClear}>
            {t("清空", "Clear")}
          </button>
        )}
      </div>
      <button
        type="button"
        className="primary-button"
        onClick={onJoin}
        disabled={!some || joinDisabled}
      >
        {some
          ? t(`加入所选机器（${count}）`, `Join selected (${count})`)
          : t("加入所选机器", "Join selected machines")}
      </button>
    </footer>
  );
}

export function ClassDifferencesForm({
  zh,
  choices,
  labels,
  onChange,
}: {
  zh: boolean;
  // The labels the class of the chosen machines gives.
  choices: Record<string, string>;
  labels: Record<string, string>;
  onChange: (key: string, value: string) => void;
}) {
  return (
    <details className="join-node-advanced astribot-disclosure">
      <summary>
        {bilingual(zh)(
          "这几台和机型预设不一样的地方",
          "Where these machines differ from their class",
        )}
      </summary>
      <div className="form-grid astribot-input-group">
        {Object.entries(choices).map(([key, value]) => (
          <label key={key}>
            {key}
            <input
              value={labels[key] ?? value}
              onChange={(event) => onChange(key, event.target.value)}
              maxLength={63}
              autoComplete="off"
            />
          </label>
        ))}
      </div>
    </details>
  );
}
