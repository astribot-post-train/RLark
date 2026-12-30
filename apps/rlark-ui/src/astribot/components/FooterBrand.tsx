import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";

// AstriGuard identity in the footer, acknowledging upstream RLark Open Source.
export function FooterBrand({ lang }: { lang: Lang }) {
  const t = bilingual(lang === "zh");
  return (
    <strong className="platform-footer-brand">
      AstriGuard
      <span aria-hidden="true" className="platform-footer-sep">·</span>
      <span className="platform-footer-powered">
        {t("基于 RLark Open Source 构建", "Powered by RLark Open Source")}
      </span>
    </strong>
  );
}
