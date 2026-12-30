import type { Lang } from "../i18n";

export function rlarkLogos(lang: Lang) {
  return {
    lightLogo: `/rlark-logo-${lang}-light.png`,
    darkLogo: `/rlark-logo-${lang}-dark.svg`,
  };
}

export function astriGuardLogos() {
  return {
    lightLogo: "/astriguard-wordmark.svg",
    darkLogo: "/astriguard-wordmark-dark.svg",
  };
}

// Primary control-plane brand. The footer preserves attribution to RLark Open Source.
export function consoleBrand(lang: Lang) {
  return {
    name: "AstriGuard",
    ...astriGuardLogos(),
    sidebarClass: "brand brand-astriguard",
    footerClass: "platform-footer platform-footer-astribot",
    legacyName: "RLark",
    legacyLogos: rlarkLogos(lang),
  };
}

export function formatPageTitle(
  pageTitle: string,
  options: { isAdmin?: boolean; isTerminal?: boolean; lang: Lang },
): string {
  if (options.isTerminal) return "WebTerminal · AstriGuard";
  const suffix = options.isAdmin
    ? options.lang === "zh"
      ? "AstriGuard 管理后台"
      : "AstriGuard Admin"
    : "AstriGuard";
  return pageTitle ? `${pageTitle} · ${suffix}` : suffix;
}
