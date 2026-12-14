import { useEffect, useState } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router";
import { useAiBudget } from "../api/budget";
import { roleLabels, useAuth } from "../auth/AuthContext";
import { usePermissions } from "../auth/permissions";
import { apiMode } from "../config";
import { ApparatenIcon, ClientenIcon, MenuIcon, MoonIcon, OrganisatieIcon, SjablonenIcon, SunIcon, TrendsIcon } from "../components/icons";
import { Logo } from "../components/Logo";
import { formatNumber } from "../lib/format";
import { useTheme } from "./theme";

export const navigation = [
  { to: "/organisatie", label: "Organisatie", icon: OrganisatieIcon },
  { to: "/sjablonen", label: "Sjablonen", icon: SjablonenIcon },
  { to: "/clienten", label: "Cliënten", icon: ClientenIcon },
  { to: "/apparaten", label: "Apparaten", icon: ApparatenIcon },
  { to: "/trends", label: "Trends", icon: TrendsIcon },
] as const;

export function Shell() {
  const { session, logout } = useAuth();
  const identity = session?.identity;
  const [theme, toggleTheme] = useTheme();
  const [menuOpen, setMenuOpen] = useState(false);
  const { pathname } = useLocation();
  // Na het kiezen van een pagina sluit het menu op een smal scherm weer.
  useEffect(() => setMenuOpen(false), [pathname]);
  useEffect(() => {
    if (!menuOpen) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setMenuOpen(false);
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [menuOpen]);
  return (
    <div className={`app${menuOpen ? " menu-open" : ""}`}>
      <a className="skip-link" href="#inhoud">
        Naar de inhoud
      </a>
      <aside className="sidebar" id="zijbalk">
        <div className="brand">
          <Logo />
        </div>
        <nav className="nav" aria-label="Hoofdmenu">
          <ul>
            {navigation.map(({ to, label, icon: NavIcon }) => (
              <li key={to}>
                <NavLink to={to}>
                  <NavIcon />
                  {label}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
        <p className="side-foot">Voor zorgteams</p>
      </aside>
      <div className="backdrop" onClick={() => setMenuOpen(false)} aria-hidden="true" />
      <div className="main">
        <header className="topbar">
          <button
            type="button"
            className="icon-button menu-button"
            aria-label="Menu openen"
            aria-controls="zijbalk"
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen((open) => !open)}
          >
            <MenuIcon />
          </button>
          <span className="spacer" />
          <button
            type="button"
            className="icon-button"
            onClick={toggleTheme}
            aria-label={theme === "donker" ? "Lichte weergave" : "Donkere weergave"}
            title={theme === "donker" ? "Lichte weergave" : "Donkere weergave"}
          >
            {theme === "donker" ? <SunIcon /> : <MoonIcon />}
          </button>
          {identity && (
            <div className="who">
              <span className="name">{identity.name || identity.email}</span>
              {identity.role && <span className="role">{roleLabels[identity.role]}</span>}
              <button type="button" className="link-button" onClick={logout}>
                Uitloggen
              </button>
            </div>
          )}
        </header>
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
