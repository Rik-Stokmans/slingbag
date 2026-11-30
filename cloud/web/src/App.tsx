import type { ReactNode } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { useAuth } from "./auth/AuthContext";
import { Shell } from "./layout/Shell";
import { ApparatenPage } from "./pages/apparaten/ApparatenPage";
import { ClientenPage } from "./pages/clienten/ClientenPage";
import { LoginPage } from "./pages/LoginPage";
import { NotFoundPage } from "./pages/NotFoundPage";
import { OrganisatiePage } from "./pages/organisatie/OrganisatiePage";
import { SjablonenPage } from "./pages/sjablonen/SjablonenPage";
import { TrendsPage } from "./pages/trends/TrendsPage";

function RequireAuth({ children }: { children: ReactNode }) {
  const { session } = useAuth();
  const location = useLocation();
  if (!session) return <Navigate to="/inloggen" replace state={{ from: location.pathname }} />;
  return children;
}

export function AppRoutes() {
  return (
    <Routes>
      <Route path="/inloggen" element={<LoginPage />} />
      <Route
        element={
          <RequireAuth>
            <Shell />
          </RequireAuth>
        }
      >
        <Route index element={<Navigate to="/organisatie" replace />} />
        <Route path="organisatie" element={<OrganisatiePage />} />
        <Route path="sjablonen" element={<SjablonenPage />} />
        <Route path="clienten" element={<ClientenPage />} />
        <Route path="apparaten" element={<ApparatenPage />} />
        <Route path="trends" element={<TrendsPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}
