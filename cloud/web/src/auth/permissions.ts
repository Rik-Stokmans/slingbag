// Wat mag de ingelogde medewerker? De API controleert dit ook; de app verbergt alleen knoppen die
// toch geweigerd zouden worden.
import { useAuth } from "./AuthContext";

export interface Permissions {
  /** begeleider en admin: gegevens wijzigen, opdrachten geven. */
  canEdit: boolean;
  /** admin: organisatie, locaties, medewerkers en AI-instellingen. */
  isAdmin: boolean;
}

export function permissionsFor(role: string | undefined): Permissions {
  return { canEdit: role === "admin" || role === "begeleider", isAdmin: role === "admin" };
}

export function usePermissions(): Permissions {
  const { session } = useAuth();
  return permissionsFor(session?.identity.role);
}
