import { useEffect, useRef, useState } from "react";
import { ChevronDown, Plus } from "lucide-react";
import type { Lang } from "../../i18n";
import { astriGuardLogos } from "../consoleBrand";
import { bilingual } from "../i18n";
import type { ThemePreference } from "../lib/theme";
import { withWebBase } from "../lib/webBase";

export interface TopNavTab {
  id: string;
  zh: string;
  en: string;
  groupStart?: boolean;
  target?: [page: string, sub?: string];
}

export const ADMIN_TOP_TABS: TopNavTab[] = [
  { id: "dashboard", zh: "总览", en: "Overview" },
  { id: "stations", zh: "场站", en: "Stations" },
  {
    id: "clusters",
    zh: "集群",
    en: "Clusters",
    groupStart: true,
    target: ["clusters-list"],
  },
  { id: "jobs", zh: "任务", en: "Jobs" },
  {
    id: "network",
    zh: "网络",
    en: "Network",
    target: ["network-observability"],
  },
  { id: "storageClass", zh: "存储", en: "Storage" },
  { id: "image-registries", zh: "镜像", en: "Registries" },
  { id: "iam", zh: "权限", en: "IAM", groupStart: true },
  {
    id: "system",
    zh: "系统",
    en: "System",
    target: ["config"],
  },
];

export const ADMIN_SUB_TABS: Record<string, TopNavTab[]> = {
  stations: [
    { id: "stations-list", zh: "场站列表", en: "Stations", target: ["stations"] },
    { id: "stations-join", zh: "加入节点", en: "Join Nodes", target: ["stations", "join"] },
    { id: "stations-network", zh: "扫描设置", en: "Discovery", target: ["stations", "network"] },
    { id: "stations-models", zh: "机器人型号", en: "Robot Models", target: ["stations", "models"] },
  ],
  clusters: [
    { id: "clusters-list", zh: "集群列表", en: "Cluster List", target: ["clusters-list"] },
    { id: "clusters-nodes", zh: "节点管理", en: "Nodes", target: ["clusters-nodes"] },
    { id: "addons", zh: "组件市场", en: "Addons", target: ["addons"] },
    { id: "upgrades", zh: "集群升级", en: "Upgrades", target: ["upgrades"] },
    { id: "create-cluster", zh: "新建集群", en: "New Cluster", target: ["create-cluster"] },
  ],
  network: [
    { id: "network-observability", zh: "网络观测", en: "Network Observability", target: ["network-observability"] },
    { id: "domains", zh: "网络域", en: "Domains", target: ["domains"] },
  ],
  system: [
    { id: "config", zh: "系统配置", en: "System Config", target: ["config"] },
    { id: "ssh-keys", zh: "SSH 公钥", en: "SSH Keys", target: ["ssh-keys"] },
    { id: "api", zh: "接口参考", en: "API Reference", target: ["api"] },
  ],
};

export const USER_TOP_TABS: TopNavTab[] = [
  { id: "overview", zh: "总览", en: "Overview" },
  { id: "clusters-management", zh: "集群", en: "Clusters" },
  { id: "clusters-nodes", zh: "节点", en: "Nodes" },
  { id: "jobs", zh: "任务", en: "Jobs", groupStart: true },
  { id: "workflows", zh: "工作流", en: "Workflows" },
  { id: "storageClass", zh: "存储", en: "Storage", groupStart: true },
  { id: "ssh-keys", zh: "密钥", en: "SSH Keys" },
];

export function resolveAdminGroup(page: string): string {
  if (page === "dashboard") return "dashboard";
  if (page === "stations") return "stations";
  if (
    page === "clusters-list" ||
    page === "clusters-nodes" ||
    page === "addons" ||
    page === "upgrades" ||
    page === "create-cluster"
  ) {
    return "clusters";
  }
  if (page === "jobs") return "jobs";
  if (page === "network-observability" || page === "domains") return "network";
  if (page === "storageClass" || page === "files") return "storageClass";
  if (page === "image-registries") return "image-registries";
  if (page === "iam") return "iam";
  if (page === "config" || page === "ssh-keys" || page === "api") return "system";
  return page;
}

export function resolveAdminSubTabId(page: string, sub: string): string {
  if (page === "stations") {
    if (sub === "join") return "stations-join";
    if (sub === "network") return "stations-network";
    if (sub === "models") return "stations-models";
    return "stations-list";
  }
  return page;
}

export function AccountMenu({
  userName,
  roleLabel,
  lang,
  themePreference,
  onLangChange,
  onThemeChange,
  onLogout,
  switchHref,
  switchLabel,
}: {
  userName: string;
  roleLabel: string;
  lang: Lang;
  themePreference: ThemePreference;
  onLangChange: (lang: Lang) => void;
  onThemeChange: (pref: ThemePreference) => void;
  onLogout: () => void;
  switchHref?: string;
  switchLabel?: string;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const t = bilingual(lang === "zh");
  const displayName = userName.trim() || t("用户", "User");
  const avatarText = Array.from(displayName.replace(/\s+/g, ""))
    .slice(0, 1)
    .join("")
    .toUpperCase();

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const themeOptions: [ThemePreference, string][] = [
    ["light", t("浅色", "Light")],
    ["dark", t("深色", "Dark")],
    ["system", t("跟随系统", "System")],
  ];

  return (
    <div className="ag-account" ref={rootRef}>
      <button
        type="button"
        className="ag-account-open"
        aria-expanded={open}
        aria-haspopup="menu"
        onClick={() => setOpen((v) => !v)}
      >
        <span className="ag-account-avatar" aria-hidden="true">
          {avatarText}
        </span>
        <span className="ag-account-name" title={displayName}>
          {displayName}
        </span>
        <ChevronDown size={14} aria-hidden="true" />
      </button>
      {open && (
        <div className="ag-account-menu" role="menu">
          <div className="ag-account-head">
            <strong>{displayName}</strong>
            <span>{roleLabel}</span>
          </div>
          <div className="ag-menu-label">{t("外观", "Appearance")}</div>
          <div className="ag-menu-seg" role="group" aria-label={t("外观", "Appearance")}>
            {themeOptions.map(([value, label]) => (
              <button
                key={value}
                type="button"
                className={themePreference === value ? "active" : ""}
                aria-pressed={themePreference === value}
                onClick={() => onThemeChange(value)}
              >
                {label}
              </button>
            ))}
          </div>
          <div className="ag-menu-label">{t("语言", "Language")}</div>
          <div className="ag-menu-seg" role="group" aria-label={t("语言", "Language")}>
            <button
              type="button"
              className={lang === "zh" ? "active" : ""}
              aria-pressed={lang === "zh"}
              onClick={() => onLangChange("zh")}
            >
              中文
            </button>
            <button
              type="button"
              className={lang === "en" ? "active" : ""}
              aria-pressed={lang === "en"}
              onClick={() => onLangChange("en")}
            >
              English
            </button>
          </div>
          <div className="ag-menu-sep" />
          {switchHref && switchLabel && (
            <a className="ag-menu-item" href={switchHref} role="menuitem">
              <span>{switchLabel}</span>
              <span className="muted">↗</span>
            </a>
          )}
          <button
            type="button"
            className="ag-menu-item"
            role="menuitem"
            onClick={() => {
              setOpen(false);
              onLogout();
            }}
          >
            {t("退出登录", "Sign out")}
          </button>
        </div>
      )}
    </div>
  );
}

export function resolveAstriLoopHref(
  loc: Pick<Location, "protocol" | "hostname" | "port"> = window.location,
): string {
  // Direct office port 80 on 5090 is rejected by Fleet's Host gate; Fleet serves office direct on :33334.
  if (loc.hostname === "192.168.60.173" && (!loc.port || loc.port === "80")) {
    return `${loc.protocol}//${loc.hostname}:33334/fleet/`;
  }
  return "/fleet/";
}

export interface HeaderCrossLink {
  href: string;
  label: string;
  title?: string;
}

export interface HeaderStatusPill {
  label: string;
  tone?: "ok" | "warn" | "danger";
  title?: string;
  onClick?: () => void;
}

export function AstriGuardHeader({
  tabs,
  activeId,
  lang,
  themePreference,
  userName,
  roleLabel,
  isMockMode = false,
  createLabel,
  onCreate,
  onHome,
  onSelect,
  onLangChange,
  onThemeChange,
  onLogout,
  switchHref,
  switchLabel,
  crossLink,
  statusPill,
}: {
  tabs: TopNavTab[];
  activeId: string;
  lang: Lang;
  themePreference: ThemePreference;
  userName: string;
  roleLabel: string;
  isMockMode?: boolean;
  createLabel?: string;
  onCreate?: () => void;
  onHome: () => void;
  onSelect: (tab: TopNavTab) => void;
  onLangChange: (lang: Lang) => void;
  onThemeChange: (pref: ThemePreference) => void;
  onLogout: () => void;
  switchHref?: string;
  switchLabel?: string;
  crossLink?: HeaderCrossLink;
  statusPill?: HeaderStatusPill;
}) {
  const logos = astriGuardLogos();
  const zh = lang === "zh";
  const t = bilingual(zh);

  return (
    <header className="ag-header">
      <button
        type="button"
        className="ag-brand"
        onClick={onHome}
        aria-label={t("AstriGuard 首页", "AstriGuard home")}
      >
        <img
          src={withWebBase(logos.lightLogo)}
          alt="AstriGuard"
          className="brand-logo-light"
        />
        <img
          src={withWebBase(logos.darkLogo)}
          alt="AstriGuard"
          className="brand-logo-dark"
        />
      </button>
      <nav className="ag-tabs" aria-label={t("AstriGuard 导航", "AstriGuard navigation")}>
        {tabs.map((tab) => {
          const active = tab.id === activeId;
          const label = zh ? tab.zh : tab.en;
          return (
            <button
              key={tab.id}
              type="button"
              className={
                (active ? "active" : "") + (tab.groupStart ? " group-start" : "")
              }
              aria-current={active ? "page" : undefined}
              onClick={() => onSelect(tab)}
            >
              {label}
            </button>
          );
        })}
      </nav>
      <div className="ag-header-right">
        {crossLink && (
          <a
            className="ag-header-link"
            href={crossLink.href}
            title={crossLink.title}
          >
            <span>{crossLink.label}</span>
            <span aria-hidden="true">↗</span>
          </a>
        )}
        {statusPill && (
          <button
            type="button"
            className={`ag-status-pill ${statusPill.tone ?? "ok"}`}
            title={statusPill.title}
            onClick={statusPill.onClick}
          >
            <span
              className={`ag-live-dot ${statusPill.tone ?? "ok"}`}
              aria-hidden="true"
            />
            <span className="ag-status-pill-text">{statusPill.label}</span>
          </button>
        )}
        {isMockMode && (
          <span className="ag-mock-pill" title={t("当前使用 Mock 数据", "Using mock data")}>
            Mock
          </span>
        )}
        {onCreate && createLabel && (
          <button type="button" className="primary-button" onClick={onCreate}>
            <Plus size={15} aria-hidden="true" />
            <span>{createLabel}</span>
          </button>
        )}
        <AccountMenu
          userName={userName}
          roleLabel={roleLabel}
          lang={lang}
          themePreference={themePreference}
          onLangChange={onLangChange}
          onThemeChange={onThemeChange}
          onLogout={onLogout}
          switchHref={switchHref}
          switchLabel={switchLabel}
        />
      </div>
    </header>
  );
}

export function AstriGuardSubTabs({
  tabs,
  activeId,
  lang,
  onSelect,
}: {
  tabs: TopNavTab[];
  activeId: string;
  lang: Lang;
  onSelect: (tab: TopNavTab) => void;
}) {
  const zh = lang === "zh";
  return (
    <div className="ag-subtabs" role="tablist">
      {tabs.map((tab) => {
        const active = tab.id === activeId;
        return (
          <button
            key={tab.id}
            type="button"
            role="tab"
            className={active ? "active" : ""}
            aria-selected={active}
            onClick={() => onSelect(tab)}
          >
            {zh ? tab.zh : tab.en}
          </button>
        );
      })}
    </div>
  );
}
