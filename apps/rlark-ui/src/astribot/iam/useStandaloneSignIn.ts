import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../../api";
import { standardRoles, userFromDto, type IAMUser } from "./api";
import { iamClient } from "./client";
import { iamText as text } from "./i18n";
import { persistNativeSession } from "./portal";

// Signing in and out on the page itself, which only the dev server and the mock console do: a published console
// signs in at /login (iam/portal.ts).

async function authenticate(name: string, password: string, zh: boolean): Promise<IAMUser> {
  const result = await iamClient.login(name, password);
  // A robot operator works on the page of their own, not in this console.
  if (!standardRoles.includes(result.role)) throw new Error(text(zh, "invalidLoginResponse"));
  persistNativeSession(result.token, result.role, result.user.username);
  return userFromDto(result.user);
}

function loginFailureMessage(error: unknown, zh: boolean): string {
  const status = error instanceof ApiError ? error.status : 0;
  const message = (error as Error).message;
  if (status === 403 && message === "account disabled") return text(zh, "accountDisabled");
  return status === 401 ? text(zh, "loginError") : message;
}

export type LoginForm = ReturnType<typeof useLoginForm>;

export function useLoginForm(zh: boolean, onAuthenticated: (user: IAMUser) => Promise<void>) {
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const signIn = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setError("");
    if (!name.trim() || !password) {
      setError(text(zh, "required"));
      return;
    }
    setLoading(true);
    try {
      const user = await authenticate(name.trim(), password, zh);
      setPassword("");
      await onAuthenticated(user);
    } catch (reason) {
      setError(loginFailureMessage(reason, zh));
    } finally {
      setLoading(false);
    }
  };

  const clearCredentials = () => {
    setName("");
    setPassword("");
  };
  return { name, setName, password, setPassword, error, setError, loading, signIn, clearCredentials };
}

// Ends the server's session; what went wrong, "" when it ended or was gone already.
export async function endServerSession(): Promise<string> {
  try {
    await iamClient.logout();
    return "";
  } catch (error) {
    return error instanceof ApiError && error.status === 401 ? "" : (error as Error).message;
  }
}

// The sign-out of the IAM page while it is open on a console without the portal.
let openPageSignOut: (() => Promise<void>) | undefined;

export function useAccountMenuSignOut(signOut: () => Promise<void>) {
  useEffect(() => {
    openPageSignOut = signOut;
    return () => {
      openPageSignOut = undefined;
    };
  }, [signOut]);
}

// The console's account menu signs out through the open IAM page, which then shows its own sign-in; false when no such
// page is open.
export function signOutOfOpenIamPage(): boolean {
  if (!openPageSignOut) return false;
  void openPageSignOut();
  return true;
}
