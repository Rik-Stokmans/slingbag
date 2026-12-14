import { createContext, useCallback, useContext, useMemo, useRef, useState, type ReactNode } from "react";
import { createApiClient, errorMessage, type ApiClient, type Identity, type Schemas } from "../api/client";

export type AuthMode = "dev" | "demo" | "oidc";

interface Session {
  token: string;
  expiresAt: string;
  identity: Identity;
}

interface AuthState {
  mode: AuthMode;
  session: Session | null;
  api: ApiClient;
  devLogin: (request: Schemas["DevLoginRequest"]) => Promise<void>;
  logout: () => void;
}

const AuthContext = createContext<AuthState | null>(null);
const STORAGE_KEY = "slingbag.sessie";

// Opslag kan ontbreken of geblokkeerd zijn (privévenster); de app werkt dan zonder te onthouden.
function loadSession(storage: Storage | undefined): Session | null {
  try {
    const raw = storage?.getItem(STORAGE_KEY);
    if (!raw) return null;
    const session = JSON.parse(raw) as Session;
    if (!session.token || new Date(session.expiresAt).getTime() <= Date.now()) return null;
    return session;
  } catch {
    return null;
  }
}

function saveSession(storage: Storage | undefined, session: Session | null) {
  try {
    if (session) storage?.setItem(STORAGE_KEY, JSON.stringify(session));
    else storage?.removeItem(STORAGE_KEY);
  } catch {
    // niet erg: dan moet je na verversen opnieuw inloggen
  }
}

function defaultStorage(): Storage | undefined {
  try {
    return window.sessionStorage;
  } catch {
    return undefined;
  }
}

export interface AuthProviderProps {
  children: ReactNode;
  mode?: AuthMode;
  baseUrl?: string;
  fetch?: typeof fetch;
  storage?: Storage;
}

export function AuthProvider({ children, mode, baseUrl, fetch, storage }: AuthProviderProps) {
  const store = storage ?? defaultStorage();
  const [session, setSession] = useState<Session | null>(() => loadSession(store));
  const sessionRef = useRef(session);
  sessionRef.current = session;

  const logout = useCallback(() => {
    saveSession(store, null);
    setSession(null);
  }, [store]);

  const api = useMemo(
    () =>
      createApiClient({
        ...(baseUrl !== undefined ? { baseUrl } : {}),
        ...(fetch ? { fetch } : {}),
        getToken: () => sessionRef.current?.token ?? null,
        getOrgId: () => sessionRef.current?.identity.org_id ?? null,
        onUnauthorized: logout,
      }),
    [baseUrl, fetch, logout],
  );

  const devLogin = useCallback(
    async (request: Schemas["DevLoginRequest"]) => {
      const { data, error } = await api.POST("/v1/auth/dev/login", { body: request });
      if (error || !data) throw new Error(errorMessage(error));
      const next: Session = { token: data.token, expiresAt: data.expires_at, identity: data.identity };
      saveSession(store, next);
      setSession(next);
    },
    [api, store],
  );

  const envMode = import.meta.env.VITE_AUTH_MODE;
  const resolvedMode: AuthMode = mode ?? (envMode === "oidc" ? "oidc" : envMode === "demo" ? "demo" : "dev");
  const value = useMemo<AuthState>(
    () => ({ mode: resolvedMode, session, api, devLogin, logout }),
    [resolvedMode, session, api, devLogin, logout],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth moet binnen <AuthProvider> staan");
  return ctx;
}

export const roleLabels: Record<Identity["role"] & string, string> = {
  admin: "Beheerder",
  begeleider: "Begeleider",
  alleen_lezen: "Alleen lezen",
};
