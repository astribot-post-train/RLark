import { iamApi, type IAMRole } from "./api.js";

export interface DemoAccount {
  badge: string;
  username: string;
  password: string;
  role: IAMRole;
}

export const iamMockMode = import.meta.env !== undefined && import.meta.env.VITE_DATA_MODE === "mock";

const loadMock = () => import("./mockAdapter.js");

// The mock is loaded with the first call, so a console on a backend never fetches it.
function mockClient(): typeof iamApi {
  let loaded: Promise<typeof iamApi> | undefined;
  const call =
    (name: keyof typeof iamApi) =>
    async (...args: unknown[]) => {
      const client = await (loaded ??= loadMock().then((mock) => mock.createMockIamApi()));
      return (client[name] as (...args: unknown[]) => unknown)(...args);
    };
  const names = Object.keys(iamApi) as (keyof typeof iamApi)[];
  return Object.fromEntries(names.map((name) => [name, call(name)])) as typeof iamApi;
}

export const iamClient = iamMockMode ? mockClient() : iamApi;

export async function loadDemoAccounts(): Promise<DemoAccount[]> {
  return iamMockMode ? (await loadMock()).iamDemoAccounts : [];
}
