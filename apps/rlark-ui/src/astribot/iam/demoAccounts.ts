import { isMockMode } from "../../config.js";
import type { IAMRole } from "./api.js";

export interface DemoAccount {
  badge: string;
  username: string;
  password: string;
  role: IAMRole;
}

export async function loadDemoAccounts(): Promise<DemoAccount[]> {
  return isMockMode ? (await import("./mockAdapter.js")).iamDemoAccounts : [];
}
