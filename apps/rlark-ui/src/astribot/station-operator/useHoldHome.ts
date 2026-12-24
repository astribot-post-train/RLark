import { useEffect, useRef, useState } from "react";
import { randomUUID } from "../lib/randomUUID";
import { API_BASE, jsonCommand, readJSON, type Session } from "./client";
import { guestStationKey, type RobotStation } from "./guestStation";
import { requestTarget, type TargetRequest } from "./operatorActions";

function startHoldSession(
  token: string,
  target: TargetRequest,
  onBegin: () => void,
  onEnd: () => void,
  onError: () => void,
): () => void {
  let held = true;
  let timer = 0;
  const send = (action: string, keepalive = false) =>
    readJSON(`${API_BASE}/robots/pose`, { method: "POST", keepalive, ...jsonCommand(token, { action, robots: [target] }) });
  const release = () => {
    if (!held) return;
    held = false;
    window.clearTimeout(timer);
    onEnd();
    void send("hold-release", true).catch(() => {});
  };
  const renew = async () => {
    if (!held) return;
    try {
      await send("hold-renew");
      if (held) timer = window.setTimeout(() => void renew(), 650);
    } catch {
      release();
    }
  };
  void send("hold-begin")
    .then(() => {
      onBegin();
      if (held) void renew();
      else void send("hold-release", true).catch(() => {});
    })
    .catch(() => {
      release();
      onError();
    });
  return release;
}

// Home moves only while it is held: a begin, a renewal every 650 ms and a release the moment the hold ends.
export function useHoldHome(
  session: Session | undefined,
  inFlight: { current: boolean },
  track: (target: TargetRequest, action: string) => void,
  setMessage: (msg: string) => void,
) {
  const [holdTarget, setHoldTarget] = useState("");
  const releaseHold = useRef<() => void>(() => {});
  const holdActive = useRef(false);

  useEffect(() => {
    const release = () => releaseHold.current();
    const hidden = () => { if (document.hidden) release(); };
    window.addEventListener("blur", release);
    window.addEventListener("pagehide", release);
    window.addEventListener("pointerup", release);
    document.addEventListener("visibilitychange", hidden);
    return () => {
      release();
      window.removeEventListener("blur", release);
      window.removeEventListener("pagehide", release);
      window.removeEventListener("pointerup", release);
      document.removeEventListener("visibilitychange", hidden);
    };
  }, []);

  function beginHold(station: RobotStation) {
    if (!session || inFlight.current || holdActive.current) return;
    holdActive.current = true;
    const target = requestTarget(station, randomUUID());
    setHoldTarget(guestStationKey(station));
    releaseHold.current = startHoldSession(
      session.token,
      target,
      () => track(target, "回位"),
      () => {
        holdActive.current = false;
        releaseHold.current = () => {};
        setHoldTarget("");
      },
      () => setMessage("回位请求未确认"),
    );
  }

  return { holdTarget, beginHold, releaseHold };
}
