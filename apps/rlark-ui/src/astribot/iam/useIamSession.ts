import { useEffect, useState } from "react";
import { ApiError, clearAuthSession } from "../../api";
import type { AuditEvent, IAMSessionView, IAMUser } from "./api";
import { iamClient } from "./client";
import { addressPath, iamPortalEnabled, returnToPortal, signOutOfConsole } from "./portal";
import type { PageSignIn } from "./useLoginForm";
import { useStandaloneSession, type PageSession } from "./useStandaloneSignIn";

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
        if (!cancelled) await enter(user, () => !cancelled);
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

// The page's requests: whether one is running and what the last one was refused with.
function useRequests(onSessionEnded: () => void) {
  const [apiLoading, setApiLoading] = useState(false);
  const [apiError, setApiError] = useState("");

  const handleApiError = (error: unknown, onRefused: (message: string) => void = setApiError) => {
    if (error instanceof ApiError && error.status === 401) onSessionEnded();
    else onRefused((error as Error).message);
  };
  // Gives what went wrong, "" when nothing did.
  const run = async (work: () => Promise<unknown>, onRefused?: (message: string) => void): Promise<string> => {
    setApiLoading(true);
    setApiError("");
    try {
      await work();
      return "";
    } catch (error) {
      handleApiError(error, onRefused);
      return (error as Error).message;
    } finally {
      setApiLoading(false);
    }
  };
  return { apiLoading, setApiLoading, apiError, setApiError, handleApiError, run };
}

// A published console leaves for the portal when its session ends, so it never shows a sign-in form of its own.
const portalSession: ReturnType<typeof useStandaloneSession> = {
  name: "",
  error: "",
  signedIn: () => undefined,
  expired: () => void returnToPortal(addressPath(window.location)),
  passwordChanged: () => void signOutOfConsole("/admin/iam"),
  signOut: () => signOutOfConsole(addressPath(window.location)),
};
const usePageSession = iamPortalEnabled() ? () => portalSession : useStandaloneSession;

export type IamSession = ReturnType<typeof useIamSession>;

// Who is signed in, how the page learns it and how it ends.
export function useIamSession(
  zh: boolean,
  { onSignedIn, ...events }: Pick<PageSession, "onSignedOut" | "onPasswordChanged"> & { onSignedIn: (user: IAMUser) => void },
) {
  const { enter, ...account } = useAccountData();
  const requests = useRequests(() => pageSession.expired());
  const { handleApiError, setApiLoading, setApiError, run } = requests;

  const forgetSession = () => {
    clearAuthSession();
    account.setCurrentUserId(null);
    account.setCurrentSessionId(null);
  };
  const pageSession = usePageSession({ zh, forgetSession, run, setApiError, ...events });
  const { sessionChecked, retrySession } = useSessionCheck({ enter, handleApiError, setApiLoading, setApiError });

  const signIn: PageSignIn = {
    name: pageSession.name,
    error: pageSession.error,
    onSignedIn: async (user) => {
      pageSession.signedIn(user);
      onSignedIn(user);
      await enter(user).catch(handleApiError);
    },
  };

  return {
    ...account,
    signIn,
    apiLoading: requests.apiLoading,
    sessionChecked,
    apiError: requests.apiError,
    run,
    retrySession,
    passwordChanged: pageSession.passwordChanged,
    signOut: pageSession.signOut,
  };
}
