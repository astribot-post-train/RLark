import { useState, type FormEvent } from "react";
import { ApiError } from "../../api";
import { standardRoles, type IAMUser } from "./api";
import { iamClient } from "./client";
import { iamText as text } from "./i18n";
import { persistNativeSession } from "./portal";

// What the page's own sign-in form starts with, and what it does with who signed in.
export interface PageSignIn {
  name: string;
  error: string;
  onSignedIn: (user: IAMUser) => Promise<void>;
}

async function authenticate(name: string, password: string, zh: boolean): Promise<IAMUser> {
  const result = await iamClient.login(name, password);
  // A robot operator works on the page of their own, not in this console.
  if (!standardRoles.includes(result.role)) throw new Error(text(zh, "invalidLoginResponse"));
  persistNativeSession(result.token, result.role, result.user.username);
  return result.user;
}

function loginFailureMessage(error: unknown, zh: boolean): string {
  const status = error instanceof ApiError ? error.status : 0;
  const message = (error as Error).message;
  if (status === 403 && message === "account disabled") return text(zh, "accountDisabled");
  return status === 401 ? text(zh, "loginError") : message;
}

export type LoginForm = ReturnType<typeof useLoginForm>;

export function useLoginForm(zh: boolean, start: PageSignIn) {
  const [name, setName] = useState(start.name);
  const [password, setPassword] = useState("");
  const [error, setError] = useState(start.error);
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
      await start.onSignedIn(user);
    } catch (reason) {
      setError(loginFailureMessage(reason, zh));
    } finally {
      setLoading(false);
    }
  };

  return { name, setName, password, setPassword, error, loading, signIn };
}
