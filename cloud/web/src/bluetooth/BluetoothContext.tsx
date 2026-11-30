// Eén bluetoothverbinding voor de hele app, zodat je tussen pagina's kunt wisselen zonder de
// slingbag opnieuw te kiezen.
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { useAuth } from "../auth/AuthContext";
import { usePermissions } from "../auth/permissions";
import { Bridge } from "./bridge";
import { SlingbagConnection } from "./connection";
import { WebBluetoothLink, type BleLink } from "./link";
import type { DeviceInfo } from "./protocol";
import { detectBluetooth, type BluetoothSupport } from "./support";

export type DemoKind = "gekoppeld" | "nieuw";

interface BluetoothState {
  support: BluetoothSupport | null;
  status: "los" | "verbinden" | "verbonden";
  conn: SlingbagConnection | null;
  info: DeviceInfo | null;
  deviceName: string | null;
  /** Brug naar de cloud; alleen voor begeleiders en beheerders (doorgeven vraagt die rol). */
  bridge: Bridge | null;
  error: string | null;
  /** Demomodus: een nagebootste slingbag is beschikbaar. */
  demoAvailable: boolean;
  connect: () => Promise<void>;
  connectDemo: (kind: DemoKind) => Promise<void>;
  disconnect: () => void;
  refreshInfo: () => Promise<void>;
}

const BluetoothContext = createContext<BluetoothState | null>(null);

export interface BluetoothProviderProps {
  children: ReactNode;
  /** Kiest en verbindt een slingbag; standaard het systeemvenster van Web Bluetooth. */
  requestLink?: () => Promise<BleLink>;
  /** Maakt een nagebootste slingbag (alleen in de demomodus en tests). */
  createDemoLink?: (kind: DemoKind) => Promise<BleLink>;
  /** Vaste uitkomst van de browsercontrole (tests). */
  support?: BluetoothSupport;
}

export function BluetoothProvider({ children, requestLink, createDemoLink, support: fixedSupport }: BluetoothProviderProps) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const [support, setSupport] = useState<BluetoothSupport | null>(fixedSupport ?? null);
  const [conn, setConn] = useState<SlingbagConnection | null>(null);
  const [info, setInfo] = useState<DeviceInfo | null>(null);
  const [status, setStatus] = useState<BluetoothState["status"]>("los");
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (fixedSupport) return;
    let cancelled = false;
    void detectBluetooth().then((result) => {
      if (!cancelled) setSupport(result);
    });
    return () => {
      cancelled = true;
    };
  }, [fixedSupport]);

  // Met de rol 'alleen lezen' geen brug: dan gaat er niets van of naar de slingbag via deze telefoon.
  const bridge = useMemo(
    () => (canEdit && conn && info?.device_id ? new Bridge(api, conn, info.device_id) : null),
    [api, canEdit, conn, info?.device_id],
  );

  useEffect(() => {
    if (!bridge) return;
    bridge.start();
    return () => bridge.stop();
  }, [bridge]);

  const attach = useCallback(async (getLink: () => Promise<BleLink>) => {
    setStatus("verbinden");
    setError(null);
    try {
      const link = await getLink();
      const next = new SlingbagConnection(link);
      const nextInfo = await next.open();
      link.onDisconnect(() => {
        setConn((current) => (current === next ? null : current));
        setInfo(null);
        setStatus("los");
        setError("De verbinding met de slingbag is verbroken.");
      });
      setConn(next);
      setInfo(nextInfo);
      setStatus("verbonden");
    } catch (err) {
      setStatus("los");
      const name = err instanceof DOMException ? err.name : "";
      // Venster gesloten zonder keuze: geen foutmelding nodig.
      if (name === "NotFoundError" || name === "AbortError") return;
      setError(`Verbinden is niet gelukt: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, []);

  const connect = useCallback(() => attach(requestLink ?? (() => WebBluetoothLink.request())), [attach, requestLink]);
  const connectDemo = useCallback(
    (kind: DemoKind) => (createDemoLink ? attach(() => createDemoLink(kind)) : Promise.resolve()),
    [attach, createDemoLink],
  );

  const disconnect = useCallback(() => {
    setConn((current) => {
      current?.close();
      return null;
    });
    setInfo(null);
    setStatus("los");
    setError(null);
  }, []);

  const refreshInfo = useCallback(async () => {
    if (!conn) return;
    try {
      setInfo({ ...(await conn.refreshInfo()) });
    } catch (err) {
      setError(`De slingbag gaf geen nieuwe informatie: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [conn]);

  const value = useMemo<BluetoothState>(
    () => ({
      support,
      status,
      conn,
      info,
      deviceName: conn?.link.name ?? null,
      bridge,
      error,
      demoAvailable: Boolean(createDemoLink),
      connect,
      connectDemo,
      disconnect,
      refreshInfo,
    }),
    [support, status, conn, info, bridge, error, createDemoLink, connect, connectDemo, disconnect, refreshInfo],
  );
  return <BluetoothContext.Provider value={value}>{children}</BluetoothContext.Provider>;
}

export function useBluetooth(): BluetoothState {
  const ctx = useContext(BluetoothContext);
  if (!ctx) throw new Error("useBluetooth moet binnen <BluetoothProvider> staan");
  return ctx;
}
