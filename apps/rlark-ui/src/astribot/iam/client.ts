import { isMockMode } from "../../config.js";
import { iamApi, type IAMRole } from "./api.js";

export interface DemoAccount {
  badge: string;
  username: string;
  password: string;
  role: IAMRole;
}

export let iamClient = iamApi;

// The mock console puts its own in before it renders (installMockBackend).
export function setIamClient(client: typeof iamApi) {
  iamClient = client;
}

export async function loadDemoAccounts(): Promise<DemoAccount[]> {
  return isMockMode ? (await import("./mockAdapter.js")).iamDemoAccounts : [];
}
