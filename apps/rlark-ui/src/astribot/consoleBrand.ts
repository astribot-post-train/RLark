import type { Lang } from "../i18n";
import { iamPortalEnabled } from "./iam/portal";
import astribotDark from "./iam/assets/astribot-logo-dark.png";
import astribotLight from "./iam/assets/astribot-logo-light.png";

export function rlarkLogos(lang: Lang) {
  return { lightLogo: `/rlark-logo-${lang}-light.png`, darkLogo: `/rlark-logo-${lang}-dark.svg` };
}

// The brand in the sidebar: Astribot's on a console behind the portal, whose footer then carries RLark's logo.
export function consoleBrand(lang: Lang) {
  if (!iamPortalEnabled())
    return { name: "RLark", ...rlarkLogos(lang), sidebarClass: "brand", footerClass: "platform-footer" };
  return {
    name: "Astribot",
    lightLogo: astribotLight,
    darkLogo: astribotDark,
    sidebarClass: "brand brand-astribot",
    footerClass: "platform-footer platform-footer-astribot",
  };
}
