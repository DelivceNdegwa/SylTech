"use client";

import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";

import { api, ApiError, type CurrentISP, type User } from "./api";

type Session = {
  user: User;
  isp: CurrentISP | null; // null for platform staff without an ISP workspace
  reload: () => Promise<void>;
};

const SessionContext = createContext<Session | null>(null);

export function useSession(): Session {
  const ctx = useContext(SessionContext);
  if (!ctx) throw new Error("useSession must be used inside <SessionProvider>");
  return ctx;
}

type State =
  | { status: "loading" }
  | { status: "ready"; user: User; isp: CurrentISP | null }
  | { status: "error"; message: string };

export function SessionProvider({
  children,
  fallback,
  onSignedOut,
  scope = "isp",
}: {
  scope?: "isp" | "platform";
  children: ReactNode;
  fallback: (state: { status: "loading" } | { status: "error"; message: string }) => ReactNode;
  onSignedOut: () => void;
}) {
  const [state, setState] = useState<State>({ status: "loading" });

  const load = useCallback(async () => {
    try {
      if (scope === "platform") {
        setState({ status: "ready", user: await api<User>("/platform-auth/me"), isp: null });
        return;
      }
      const user = await api<User>("/auth/me");
      const ispId = user.memberships[0]?.isp_id;
      const isp = ispId ? await api<CurrentISP>("/isp/current", { ispId }) : null;
      setState({ status: "ready", user, isp });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return onSignedOut();
      setState({ status: "error", message: err instanceof ApiError ? err.message : "Couldn't reach Syltech." });
    }
  }, [onSignedOut, scope]);

  useEffect(() => {
    load();
  }, [load]);

  if (state.status !== "ready") return <>{fallback(state)}</>;
  return (
    <SessionContext.Provider value={{ user: state.user, isp: state.isp, reload: load }}>
      {children}
    </SessionContext.Provider>
  );
}
