import { NavLink, Outlet } from "react-router";
import { roleLabels, useAuth } from "../auth/AuthContext";
import { apiMode } from "../config";

export const navigation = [
  { to: "/organisatie", label: "Organisatie" },
  { to: "/sjablonen", label: "Sjablonen" },
  { to: "/clienten", label: "Cliënten" },
  { to: "/apparaten", label: "Apparaten" },
  { to: "/trends", label: "Trends" },
] as const;

export function Shell() {
  const { session, logout } = useAuth();
  const identity = session?.identity;
  return (
    <div className="shell">
      <a className="skip-link" href="#inhoud">
        Naar de inhoud
      </a>
      <header className="topbar">
        <div className="brand">
          <img src="/icon.svg" alt="" width={32} height={32} />
          <span>Slingbag</span>
        </div>
        {identity && (
          <div className="who">
            <span>{identity.name || identity.email}</span>
            {identity.role && <span className="role">{roleLabels[identity.role]}</span>}
            <button type="button" className="link-button" onClick={logout}>
              Uitloggen
            </button>
          </div>
        )}
      </header>
      <nav className="nav" aria-label="Hoofdmenu">
        <ul>
          {navigation.map((item) => (
            <li key={item.to}>
              <NavLink to={item.to}>{item.label}</NavLink>
            </li>
          ))}
        </ul>
      </nav>
      <main id="inhoud" className="content">
        {apiMode() === "mock" && (
          <p className="demo-banner" role="note">
            Demomodus: alle gegevens zijn verzonnen en blijven in deze browser. Er is geen verbinding met de echte API.
          </p>
        )}
        <Outlet />
      </main>
    </div>
  );
}
