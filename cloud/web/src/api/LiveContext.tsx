import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useAuth } from "../auth/AuthContext";
import { defaultBaseUrl } from "./client";
import { WebSocketLiveSource, type LiveListener, type LiveSource, type LiveState } from "./live";

const LiveContext = createContext<LiveSource | null>(null);

/** Geeft de live-bron door; zonder `source` een WebSocket naar de API met het token van de sessie. */
export function LiveProvider({ source, children }: { source?: LiveSource; children: ReactNode }) {
  const { session } = useAuth();
  const tokenRef = useRef(session?.token ?? null);
  tokenRef.current = session?.token ?? null;
  const value = useMemo(
    () => source ?? new WebSocketLiveSource({ getToken: () => tokenRef.current, baseUrl: defaultBaseUrl() }),
    [source],
  );
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>;
}

/** Luistert naar live-berichten zolang het onderdeel zichtbaar is. */
export function useLive(listener: LiveListener): LiveState {
  const source = useContext(LiveContext);
  const ref = useRef(listener);
  ref.current = listener;
  const [state, setState] = useState<LiveState>(source?.state ?? "uit");
  useEffect(() => {
    if (!source) return;
    const off = source.subscribe((message) => ref.current(message));
    const offState = source.onState(setState);
    setState(source.state);
    return () => {
      off();
      offState();
    };
  }, [source]);
  return state;
}
