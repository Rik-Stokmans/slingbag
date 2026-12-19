import type { ReactNode } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { LiveProvider } from "./api/LiveContext";
import type { LiveSource } from "./api/live";
import { useAuth } from "./auth/AuthContext";
import { BluetoothProvider, type BluetoothProviderProps } from "./bluetooth/BluetoothContext";
import { Shell } from "./layout/Shell";
import { ApparaatDetailPage } from "./pages/apparaten/ApparaatDetailPage";
import { ApparatenPage } from "./pages/apparaten/ApparatenPage";
import { BluetoothPage } from "./pages/apparaten/BluetoothPage";
import { ClientDetailPage } from "./pages/clienten/ClientDetailPage";
import { ClientenPage } from "./pages/clienten/ClientenPage";
import { LoginPage } from "./pages/LoginPage";
import { NotFoundPage } from "./pages/NotFoundPage";
import { OrganisatiePage } from "./pages/organisatie/OrganisatiePage";
import { NieuwSjabloonPage } from "./pages/sjablonen/NieuwSjabloonPage";
import { SjablonenPage } from "./pages/sjablonen/SjablonenPage";
import { SjabloonDetailPage } from "./pages/sjablonen/SjabloonDetailPage";
import { TrendsPage } from "./pages/trends/TrendsPage";

function RequireAuth({ children }: { children: ReactNode }) {
  const { session } = useAuth();
  const location = useLocation();
  if (!session) return <Navigate to="/inloggen" replace state={{ from: location.pathname }} />;
  return children;
}

export interface AppRoutesProps {
  /** Live-bron; standaard een WebSocket naar de API. De demomodus en tests geven een nagebootste bron. */
  live?: LiveSource;
  /** Opties voor Bluetooth (nagebootste slingbag in de demomodus, vaste browsercontrole in tests). */
  bluetooth?: Omit<BluetoothProviderProps, "children">;
}

export function AppRoutes({ live, bluetooth }: AppRoutesProps = {}) {
  return (
    <Routes>
      <Route path="/inloggen" element={<LoginPage />} />
      <Route
        element={
          <RequireAuth>
            <LiveProvider {...(live ? { source: live } : {})}>
              <BluetoothProvider {...bluetooth}>
                <Shell />
              </BluetoothProvider>
            </LiveProvider>
          </RequireAuth>
        }
      >
        <Route index element={<Navigate to="/organisatie" replace />} />
        <Route path="organisatie" element={<OrganisatiePage />} />
        <Route path="sjablonen" element={<SjablonenPage />} />
        <Route path="sjablonen/nieuw" element={<NieuwSjabloonPage />} />
        <Route path="sjablonen/:templateId" element={<SjabloonDetailPage />} />
        <Route path="clienten" element={<ClientenPage />} />
        <Route path="clienten/:clientId" element={<ClientDetailPage />} />
        <Route path="apparaten" element={<ApparatenPage />} />
        <Route path="apparaten/bluetooth" element={<BluetoothPage />} />
        <Route path="apparaten/:deviceId" element={<ApparaatDetailPage />} />
        <Route path="trends" element={<TrendsPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}
