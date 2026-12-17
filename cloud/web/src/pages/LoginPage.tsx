import { useState, type FormEvent, type ReactNode } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";
import type { Role } from "../api/client";
import { roleLabels, useAuth } from "../auth/AuthContext";
import { Logo } from "../components/Logo";

/** Kader van het inlogscherm: marineblauwe achtergrond, wit kaartje met het merk. */
function LoginFrame({ children }: { children: ReactNode }) {
  return (
    <div className="login-page">
      <section className="login">
        <Logo size={40} />
        {children}
      </section>
    </div>
  );
}

export function LoginPage() {
  const { mode, session, devLogin } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from ?? "/organisatie";
  const [email, setEmail] = useState("");
  const [orgSlug, setOrgSlug] = useState("demo-zorg");
  const [role, setRole] = useState<Role>("admin");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (session) return <Navigate to={from} replace />;

  if (mode === "oidc") {
    return (
      <LoginFrame>
        <h1>Inloggen</h1>
        <p>
          Inloggen met het account van je organisatie (Microsoft Entra) is nog niet gebouwd. Gebruik voorlopig de
          ontwikkelomgeving.
        </p>
      </LoginFrame>
    );
  }

  if (mode === "demo") {
    return <DemoLogin from={from} />;
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await devLogin({ email, org_slug: orgSlug, role });
      navigate(from, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Inloggen is niet gelukt.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <LoginFrame>
      <h1>Inloggen</h1>
      <p className="intro">
        Ontwikkelomgeving: kies een e-mailadres, een organisatie en een rol. Bestaat de organisatie nog niet, dan wordt
        die aangemaakt.
      </p>
      <form onSubmit={submit} noValidate>
        <label>
          E-mailadres
          <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoComplete="email" />
        </label>
        <label>
          Organisatie (korte naam)
          <input value={orgSlug} onChange={(e) => setOrgSlug(e.target.value)} required pattern="[a-z0-9][a-z0-9-]{1,62}" />
        </label>
        <label>
          Rol
          <select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {(Object.keys(roleLabels) as Role[]).map((r) => (
              <option key={r} value={r}>
                {roleLabels[r]}
              </option>
            ))}
          </select>
        </label>
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <button type="submit" disabled={busy}>
          {busy ? "Bezig met inloggen…" : "Inloggen"}
        </button>
      </form>
    </LoginFrame>
  );
}

/** Demomedewerkers van de demo-organisatie (zie SeedDemo in de API): één per rol. */
export const demoAccounts: { role: Role; email: string }[] = [
  { role: "admin", email: "beheerder@demozorg.example" },
  { role: "begeleider", email: "begeleider@demozorg.example" },
  { role: "alleen_lezen", email: "lezer@demozorg.example" },
];
const DEMO_ORG = "demo-zorg";

/** Inloggen in de demo-omgeving: kies een rol en vul het demowachtwoord in. */
function DemoLogin({ from }: { from: string }) {
  const { devLogin } = useAuth();
  const navigate = useNavigate();
  const [role, setRole] = useState<Role>("admin");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const account = demoAccounts.find((a) => a.role === role) ?? demoAccounts[0]!;
    setBusy(true);
    setError(null);
    try {
      await devLogin({ email: account.email, org_slug: DEMO_ORG, role, password });
      navigate(from, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Inloggen is niet gelukt.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <LoginFrame>
      <h1>Inloggen</h1>
      <p className="intro">
        Demo-omgeving met de organisatie Demo Zorg. Kies een rol en vul het demowachtwoord in.
      </p>
      <form onSubmit={submit} noValidate>
        <label>
          Rol
          <select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {demoAccounts.map((a) => (
              <option key={a.role} value={a.role}>
                {roleLabels[a.role]} ({a.email})
              </option>
            ))}
          </select>
        </label>
        <label>
          Wachtwoord
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            autoComplete="current-password"
          />
        </label>
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <button type="submit" disabled={busy}>
          {busy ? "Bezig met inloggen…" : "Inloggen"}
        </button>
      </form>
    </LoginFrame>
  );
}
