import { useEffect, useRef, useState } from "react";
import { Radar } from "lucide-react";
import { ApiError } from "../../api";
import { useAutoRefresh } from "../../hooks";
import { siteNetworkApi, type SiteDiscoveryScan } from "../siteNetworkApi";
import { bilingual } from "../i18n";
import { randomUUID } from "../lib/randomUUID";
import "./DiscoveryScan.css";

function startFailure(reason: Error, zh: boolean): string {
  const t = bilingual(zh);
  if (reason instanceof ApiError && reason.status === 409) {
    return t(
      "站点还没有可扫描的 Hub。请检查扫描设置，等待配置下发后重试。",
      "No Hub is ready to scan. Check the site settings and retry after they apply.",
    );
  }
  // An answer without a body has no message.
  const detail = reason.message;
  if (!detail) return t("发起扫描失败，请重试。", "Could not start the scan. Try again.");
  return t(`发起扫描失败：${detail}`, `Could not start the scan: ${detail}`);
}

// A site's latest discovery scan, read every 3 s while it runs and every 10 s otherwise.
function useScanReader(site: string, zh: boolean) {
  const [scan, setScan] = useState<SiteDiscoveryScan | null>();
  const [error, setError] = useState("");
  const read = useRef<AbortController | null>(null);
  const starting = useRef(false);
  const abortRead = () => {
    read.current?.abort();
    read.current = null;
  };

  useEffect(() => abortRead, []);
  useAutoRefresh(
    async () => {
      if (!site || starting.current || read.current) return;
      const controller = new AbortController();
      read.current = controller;
      try {
        const current = await siteNetworkApi.getScan(site, controller.signal);
        if (controller.signal.aborted) return;
        setScan(current);
        setError("");
      } catch {
        if (!controller.signal.aborted) setError(bilingual(zh)("读取扫描状态失败。", "Could not load scan status."));
      } finally {
        if (read.current === controller) read.current = null;
      }
    },
    scan?.phase === "Running" ? 3000 : 10000,
    [site],
  );

  // Shows the scan a start answers with. Nothing is read meanwhile: an older answer would hide it.
  const showStarted = async (start: () => Promise<SiteDiscoveryScan>) => {
    starting.current = true;
    abortRead();
    try {
      setScan(await start());
      setError("");
    } finally {
      starting.current = false;
    }
  };
  return { scan, error, showStarted };
}

// A site's latest scan and the press that starts one. A start whose answer was lost is asked again under the same ID,
// unless a read shows that scan.
export function useDiscoveryScan(site: string, zh: boolean) {
  const { scan, error: loadError, showStarted } = useScanReader(site, zh);
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState("");
  const unanswered = useRef<string | undefined>(undefined);

  useEffect(() => {
    if (!scan || scan.id !== unanswered.current) return;
    unanswered.current = undefined;
    setStartError("");
  }, [scan]);

  const start = async () => {
    if (!site || starting || scan?.phase === "Running") return;
    const id = unanswered.current ?? randomUUID();
    unanswered.current = id;
    setStarting(true);
    setStartError("");
    try {
      await showStarted(() => siteNetworkApi.startScan(site, id));
      unanswered.current = undefined;
    } catch (reason) {
      setStartError(startFailure(reason as Error, zh));
    } finally {
      setStarting(false);
    }
  };

  return { scan, starting, start, error: startError || loadError };
}

export function DiscoveryScanControl({ zh, scan, starting, start, error, disabledReason, variant = "primary" }: {
  zh: boolean;
  scan: SiteDiscoveryScan | null | undefined;
  starting: boolean;
  start: () => Promise<void>;
  error: string;
  disabledReason?: string;
  variant?: "primary" | "secondary";
}) {
  const t = bilingual(zh);
  const running = starting || scan?.phase === "Running";
  const scanDetail = (scan: SiteDiscoveryScan) => {
    const completed = `${scan.completed}/${scan.total} Hub`;
    const time = new Date(scan.startedAt).toLocaleString(t("zh-CN", "en-GB"), { hour12: false });
    return {
      Running: t(`${completed} 已返回结果`, `${completed} reported`),
      Succeeded: t(`上次扫描 ${time}`, `Last scan ${time}`),
      Failed: t(`${scan.failed} 个 Hub 扫描失败，可重试。`, `${scan.failed} Hub scan(s) failed. Try again.`),
      TimedOut: t(`扫描超时，${completed} 已返回结果。`, `Scan timed out. ${completed} reported.`),
    }[scan.phase];
  };
  const detail = disabledReason || (scan && scanDetail(scan));
  const buttonClass = `${variant === "secondary" ? "secondary-button" : "primary-button"} station-discovery-btn${running ? " is-running" : ""}`;
  return (
    <div className="station-discovery-control">
      <button type="button" className={buttonClass} disabled={running || Boolean(disabledReason)} onClick={() => void start()}>
        <Radar size={15} className="station-discovery-icon" aria-hidden="true" />
        {running ? t("扫描中…", "Scanning…") : t("开始扫描", "Start scan")}
      </button>
      {detail && <small className="station-discovery-detail" role="status">{detail}</small>}
      {error && <small className="station-discovery-error" role="alert">{error}</small>}
    </div>
  );
}
