// De hele app renderen tegen de nep-API (MSW in Node), ingelogd met een gekozen rol.
import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import type { Identity, Role } from "../api/client";
import { LocalLiveSource } from "../api/live";
import { AppRoutes, type AppRoutesProps } from "../App";
import { AuthProvider } from "../auth/AuthContext";
import { db, ids } from "../mocks/db";
import { encodeToken } from "../mocks/handlers";

const users: Record<Role, { user_id: string; email: string; name: string }> = {
  admin: { user_id: ids.userAdmin, email: "beheer@example.org", name: "Beheerder" },
  begeleider: { user_id: ids.userAnna, email: "anna@example.org", name: "Anna" },
  alleen_lezen: { user_id: ids.userBas, email: "bas@example.org", name: "Bas" },
};

export function loginAs(role: Role): Identity {
  const user = users[role];
  const identity: Identity = { kind: "medewerker", org_id: db.org.id, role, ...user };
  window.sessionStorage.setItem(
    "slingbag.sessie",
    JSON.stringify({ token: encodeToken(identity), expiresAt: new Date(Date.now() + 3600_000).toISOString(), identity }),
  );
  return identity;
}

export function renderApp(path: string, role: Role = "begeleider", options: AppRoutesProps = {}) {
  loginAs(role);
  const live = options.live ?? new LocalLiveSource();
  const bluetooth = options.bluetooth ?? { support: { ok: true as const } };
  return render(
    <AuthProvider mode="dev" baseUrl="http://api.test">
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes live={live} bluetooth={bluetooth} />
      </MemoryRouter>
    </AuthProvider>,
  );
}
