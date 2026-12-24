import { useEffect, useState } from "react";
import { ApiError, AUTH_TOKEN_KEY, clearAuthSession } from "../../api";
import { userFromDto, type AuditEvent, type IAMSessionView, type IAMUser } from "./api";
import { iamClient } from "./client";
import { iamText as text } from "./i18n";
import { addressPath, iamPortalEnabled, returnToPortal, signOutOfConsole } from "./portal";
import { endServerSession, useLoginForm, useAccountMenuSignOut } from "./useStandaloneSignIn";

async function fetchAccount(user: IAMUser) {
  const admin = user.role === "admin";
  const [sessions, directory, events] = await Promise.all([
    iamClient.sessions(user.id),
    admin ? iamClient.userDirectory() : undefined,
    admin ? iamClient.audit() : undefined,
  ]);
  return { sessions, directory, events };
}

// The signed-in person's id and what the server said of the accounts, sessions and audit events they may see.
function useAccountData() {
  const [stationOperatorEnabled, setStationOperatorEnabled] = useState(false);
  const [users, setUsers] = useState<IAMUser[]>([]);
  const [sessions, setSessions] = useState<IAMSessionView[]>([]);
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [currentUserId, setCurrentUserId] = useState<string | null>(null);
  const [currentSessionId, setCurrentSessionId] = useState<string | null>(null);

  const applySessions = (loaded: IAMSessionView[]) => {
    setSessions(loaded);
    setCurrentSessionId(loaded.find((s) => s.current)?.id ?? null);
  };
  // Shows the person at once and the rest once it is read.
  const enter = async (user: IAMUser, isCurrent = () => true) => {
    setUsers([user]);
    setCurrentUserId(user.id);
    const account = await fetchAccount(user);
    if (!isCurrent()) return;
    applySessions(account.sessions);
    if (!account.directory || !account.events) return;
    setUsers(account.directory.users);
    setStationOperatorEnabled(account.directory.stationOperatorEnabled);
    setEvents(account.events);
  };

  return {
    stationOperatorEnabled,
    users,
    setUsers,
    sessions,
    events,
    setEvents,
    currentUser: users.find((u) => u.id === currentUserId) ?? null,
    currentUserId,
    setCurrentUserId,
    currentSessionId,
    setCurrentSessionId,
    applySessions,
    enter,
  };
}

interface SessionCheck {
  enter: (user: IAMUser, isCurrent: () => boolean) => Promise<void>;
  handleApiError: (error: unknown) => void;
  setApiLoading: (loading: boolean) => void;
  setApiError: (error: string) => void;
}

// Reads who is signed in when the page opens and again on a retry.
function useSessionCheck({ enter, handleApiError, setApiLoading, setApiError }: SessionCheck) {
  const [sessionChecked, setSessionChecked] = useState(false);
  const [sessionAttempt, setSessionAttempt] = useState(0);

  const retrySession = () => {
    setApiError("");
    setSessionChecked(false);
    setSessionAttempt((attempt) => attempt + 1);
  };

  useEffect(() => {
    let cancelled = false;
    const readSession = async () => {
      setApiLoading(true);
      setApiError("");
      try {
        const { user } = await iamClient.me();
        if (!cancelled) await enter(userFromDto(user), () => !cancelled);
      } catch (error) {
        if (!cancelled) handleApiError(error);
      }
      if (cancelled) return;
      setApiLoading(false);
      setSessionChecked(true);
    };
    void readSession();
    return () => {
      cancelled = true;
    };
    // Read once, and again only when the person asks for it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionAttempt]);

  return { sessionChecked, retrySession };
}

export type IamSession = ReturnType<typeof useIamSession>;

// Who is signed in, how the page learns it and how it ends.
export function useIamSession(
  zh: boolean,
  { onSignedIn, onSignedOut }: { onSignedIn: (user: IAMUser) => void; onSignedOut: () => void },
) {
  const { enter, ...account } = useAccountData();
  const [apiLoading, setApiLoading] = useState(false);
  const [apiError, setApiError] = useState("");

  const login = useLoginForm(zh, async (user) => {
    onSignedIn(user);
    await enter(user).catch(handleApiError);
  });

  const forgetSession = () => {
    clearAuthSession();
    account.setCurrentUserId(null);
    account.setCurrentSessionId(null);
  };

  const handleApiError = (error: unknown) => {
    if (!(error instanceof ApiError && error.status === 401)) {
      setApiError((error as Error).message);
      return;
    }
    if (iamPortalEnabled()) {
      void returnToPortal(addressPath(window.location));
      return;
    }
    const hadSession = Boolean(sessionStorage.getItem(AUTH_TOKEN_KEY));
    forgetSession();
    if (hadSession) login.setError(text(zh, "loginExpired"));
  };

  const { sessionChecked, retrySession } = useSessionCheck({ enter, handleApiError, setApiLoading, setApiError });

  const signOut = async () => {
    if (iamPortalEnabled()) {
      await signOutOfConsole(addressPath(window.location));
      return;
    }
    setApiLoading(true);
    setApiError("");
    const error = await endServerSession();
    if (error) setApiError(error);
    forgetSession();
    login.clearCredentials();
    onSignedOut();
    setApiLoading(false);
  };
  useAccountMenuSignOut(signOut);

  return {
    ...account,
    login,
    setLoginName: login.setName,
    apiLoading,
    setApiLoading,
    sessionChecked,
    apiError,
    setApiError,
    handleApiError,
    forgetSession,
    retrySession,
    signOut,
  };
}
