import { useState } from "react";
import { Printer } from "lucide-react";
import { placeTagsApi } from "../api";
import { bilingual } from "../i18n";
import { useAction } from "./useAction";
import "./placeTagsPanel.css";

// The sheets of the tags that say where a robot stands, to print.
export function PlaceTagsPanel({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  const [rows, setRows] = useState(13);
  const download = useAction();
  const save = (format: "pdf" | "desk", file: string) =>
    void download.run(async () => {
      const url = URL.createObjectURL(await placeTagsApi.sheet(format, rows));
      const link = document.createElement("a");
      link.href = url;
      link.download = file;
      link.click();
      URL.revokeObjectURL(url);
    });

  return (
    <section className="table-panel place-tags">
      <div className="storage-table-heading">
        <div>
          <strong>{t("位置标签", "Place tags")}</strong>
          <small>
            {t(
              "按「排-号」编号的 AprilTag（36h11），每排 5 个位置，左右夹爪不同。贴在站在那个位置的机器人夹爪上，看到标签就知道它在哪；机器人换了位置要换贴。每只手三个尺寸 28 / 20 / 14 mm，贴得下哪个贴哪个。桌面标定板所有位置共用一页。按 100% 打印，不要“适应页面”。",
              "AprilTags (36h11) numbered row-place, five places to a row, different for the left and right gripper. Stick them on the robot that stands there: a tag in view tells where it is, and a robot that moves gets the tags of its new place. Each hand has three sizes, 28 / 20 / 14 mm: stick whichever fits. The desk sheet is one page for all places. Print at 100%, not fit to page.",
            )}
          </small>
        </div>
        <span className="place-tags-actions">
          <label>
            {t("排数", "Rows")}
            <input type="number" min={1} max={18} value={rows} onChange={(event) => setRows(event.target.valueAsNumber || 1)} />
          </label>
          <button type="button" className="secondary-button" disabled={download.pending} onClick={() => save("pdf", "grippers.pdf")}>
            <Printer size={15} aria-hidden="true" />
            {t("夹爪标签 PDF", "Gripper tags (PDF)")}
          </button>
          <button type="button" className="secondary-button" disabled={download.pending} onClick={() => save("desk", "desk.pdf")}>
            <Printer size={15} aria-hidden="true" />
            {t("桌面标定板 PDF", "Desk sheet (PDF)")}
          </button>
        </span>
      </div>
      {download.error && <p className="error-message" role="alert">{download.error}</p>}
    </section>
  );
}
