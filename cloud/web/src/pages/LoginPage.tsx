import { useState, type FormEvent } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";
import type { Role } from "../api/client";
import { roleLabels, useAuth } from "../auth/AuthContext";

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
      <section className="login">
        <h1>Inloggen</h1>
        <p>
          Inloggen met het account van je organisatie (Microsoft Entra) is nog niet gebouwd. Gebruik voorlopig de
          ontwikkelomgeving.
        </p>
      </section>
    );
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
    <section className="login">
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
    </section>
  );
}
