import { Link, NavLink, Outlet } from "react-router";
import { useAiBudget } from "../api/budget";
import { roleLabels, useAuth } from "../auth/AuthContext";
import { usePermissions } from "../auth/permissions";
import { apiMode } from "../config";
import { formatNumber } from "../lib/format";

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
        <BudgetBanner />
        <Outlet />
      </main>
    </div>
  );
}

/** Melding voor beheerders als het AI-budget van deze maand op is. */
function BudgetBanner() {
  const { isAdmin } = usePermissions();
  const budget = useAiBudget(isAdmin);
  const status = budget.data;
  if (!isAdmin || !status?.exceeded) return null;
  return (
    <div className="warning budget-banner" role="status" aria-label="AI-budget op">
      <p>
        <strong>Het AI-budget van deze maand is op.</strong>{" "}
        {status.limit_eur != null && status.spent_eur != null && (
          <>
            Uitgegeven: € {formatNumber(status.spent_eur, 2)} van € {formatNumber(status.limit_eur, 2)}.{" "}
          </>
        )}
        De vraagbox bij Trends, de automatische weekoverzichten en nieuwe suggesties bij patronen staan stil tot de nieuwe maand begint of je het budget
        verhoogt. De hulpknop op de slingbags werkt gewoon door.
      </p>
      <p>
        <Link to="/organisatie#ai-instellingen">Budget bekijken of aanpassen</Link>
      </p>
    </div>
  );
}
