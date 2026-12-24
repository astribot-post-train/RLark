import type { Lang } from "../../i18n";
import { rlarkLogos } from "../consoleBrand";
import { iamPortalEnabled } from "../iam/portal";
import { withWebBase } from "../lib/webBase";

// RLark's name in the footer, with its logo when the sidebar shows Astribot's.
export function FooterBrand({ lang }: { lang: Lang }) {
  if (!iamPortalEnabled()) return <strong>RLark Open Source</strong>;
  const { lightLogo, darkLogo } = rlarkLogos(lang);
  return (
    <strong className="platform-footer-brand">
      <img src={withWebBase(lightLogo)} alt="" className="platform-footer-logo brand-logo-light" />
      <img src={withWebBase(darkLogo)} alt="" className="platform-footer-logo brand-logo-dark" />
      RLark Open Source
    </strong>
  );
}
