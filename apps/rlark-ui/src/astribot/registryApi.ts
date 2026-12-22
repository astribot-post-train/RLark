// Read-only browsing of a configured image registry through the Gateway: its password, repositories and tags.
import { ApiError, requestJson, withQuery } from "../api.js";
import { bilingual } from "./i18n.js";
import { withSlashes } from "./lib/slashes.js";

// What a failed read of a registry says to the person browsing it.
export function registryError(error: unknown, zh: boolean): string {
  const t = bilingual(zh);
  if (error instanceof ApiError && error.status === 403) {
    return t("浏览镜像仓库需要管理员权限。", "Registry browsing requires administrator access.");
  }
  return t(
    "读取仓库失败，请检查 Gateway 白名单、网络、证书和仓库认证后重试。",
    "Cannot read the registry. Check the Gateway allowlist, network, certificate and registry credentials, then retry.",
  );
}

/** One tag with image metadata read by the Gateway; `error` marks unreadable metadata. */
export interface RegistryTagDetail {
  tag: string;
  digest?: string;
  created?: string;
  size?: number;
  platforms?: string[];
  error?: "unavailable";
}

export interface RegistryTagDetailPage {
  items: RegistryTagDetail[];
  next: string;
}

const registryPath = (id: string) => `/api/v1/image-registries/${encodeURIComponent(id)}`;
const browseQuery = (path: string, query: Record<string, string>) => path + withSlashes(withQuery("", query));

// A page continues from the last one's `next` as `last`.
export const registryBrowseApi = {
  password(id: string, signal?: AbortSignal) {
    return requestJson<{ password: string }>(`${registryPath(id)}/password`, { signal });
  },
  repositories(id: string, last = "", signal?: AbortSignal) {
    return requestJson<{ items: string[]; next: string }>(browseQuery(`${registryPath(id)}/repositories`, { last }), { signal });
  },
  tags(id: string, repository: string, last = "", signal?: AbortSignal) {
    return requestJson<{ items: string[]; next: string }>(browseQuery(`${registryPath(id)}/tags`, { repository, last }), { signal });
  },
  tagDetails(id: string, repository: string, last = "", signal?: AbortSignal) {
    return requestJson<RegistryTagDetailPage>(browseQuery(`${registryPath(id)}/tag-details`, { repository, last }), { signal });
  },
};
