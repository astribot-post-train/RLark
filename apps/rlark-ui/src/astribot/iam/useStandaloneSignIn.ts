import { useEffect, useState } from "react";
import { ApiError, AUTH_TOKEN_KEY } from "../../api";
import type { IAMUser } from "./api";
import { iamClient } from "./client";
import { iamText as text } from "./i18n";

// The session of a page that signs in and out by itself, which only the dev server and the mock console do: a
// published console signs in at /login (iam/portal.ts).

// Ends the server's session; what went wrong, "" when it ended or was gone already.
async function endServerSession(): Promise<string> {
  try {
    await iamClient.logout();
    return "";
  } catch (error) {
    return error instanceof ApiError && error.status === 401 ? "" : (error as Error).message;
  }
}

// The sign-out of the IAM page while it is open on a console without the portal.
let openPageSignOut: (() => Promise<void>) | undefined;

function useAccountMenuSignOut(signOut: () => Promise<void>) {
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

export interface PageSession {
  zh: boolean;
  forgetSession: () => void;
  run: (work: () => Promise<unknown>) => Promise<string>;
  setApiError: (error: string) => void;
  onSignedOut: () => void;
  onPasswordChanged: () => void;
}

// How such a session begins and ends. Its sign-in form starts with the last account's name, and with why it is shown
// again when the session ran out.
export function useStandaloneSession({ zh, forgetSession, run, setApiError, onSignedOut, onPasswordChanged }: PageSession) {
  const [name, setName] = useState("");
  const [error, setError] = useState("");

  const signOut = async () => {
    await run(async () => {
      const failure = await endServerSession();
      if (failure) setApiError(failure);
      forgetSession();
      setName("");
      onSignedOut();
    });
  };
  useAccountMenuSignOut(signOut);

  return {
    name,
    error,
    signedIn: (user: IAMUser) => {
      setName(user.username);
      setError("");
    },
    expired: () => {
      const hadSession = Boolean(sessionStorage.getItem(AUTH_TOKEN_KEY));
      forgetSession();
      if (hadSession) setError(text(zh, "loginExpired"));
    },
    passwordChanged: (username: string) => {
      onPasswordChanged();
      setName(username);
      forgetSession();
    },
    signOut,
  };
}
