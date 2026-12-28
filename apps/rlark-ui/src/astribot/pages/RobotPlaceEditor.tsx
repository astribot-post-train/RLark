import { useState } from "react";
import { MapPin } from "lucide-react";
import { stationsApi } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { robotPlace } from "../lib/robotPlace";
import type { StationView } from "./stationView";

// Where the robot stands, to set by hand: Enter or the button saves, an empty field takes it off.
export function RobotPlaceEditor({ view: { item, labels, zh }, onSaved }: { view: StationView; onSaved: () => void }) {
  const t = bilingual(zh);
  const saved = robotPlace(labels);
  const [draft, setDraft] = useState(saved);
  const { pending, error, run } = useAction();
  const { name, namespace } = item.metadata;
  return (
    <form
      className="station-place-editor"
      onSubmit={(event) => {
        event.preventDefault();
        void run(async () => {
          await stationsApi.setRobotPlace(name, namespace, draft.trim());
          onSaved();
        });
      }}
    >
      <label>
        <MapPin size={14} aria-hidden="true" />
        {t("位置（排-号）", "Place (row-number)")}
        <input value={draft} placeholder="2-3" disabled={pending} onChange={(event) => setDraft(event.target.value)} />
      </label>
      <button type="submit" className="secondary-button" disabled={pending || draft.trim() === saved}>
        {t("保存", "Save")}
      </button>
      {error && <small className="error-message" role="alert">{error}</small>}
    </form>
  );
}
