import type { ReactNode } from "react";
import { Link } from "react-router";

function Page({ title, intro, children }: { title: string; intro: string; children?: ReactNode }) {
  return (
    <section className="page">
      <h1>{title}</h1>
      <p className="intro">{intro}</p>
      {children}
      <p className="notice">Dit onderdeel bouwen we nog. Hier komt straks de lijst met gegevens.</p>
    </section>
  );
}

export function OrganisatiePage() {
  return (
    <Page
      title="Organisatie"
      intro="Gegevens van je zorgorganisatie, de locaties en de medewerkers met hun rol (beheerder, begeleider of alleen lezen)."
    />
  );
}

export function SjablonenPage() {
  return (
    <Page
      title="Sjablonen"
      intro="Activiteiten die je één keer maakt en daarna voor meer cliënten gebruikt. Elke wijziging wordt een nieuwe versie; cliënten blijven op hun versie tot je ze bijwerkt."
    />
  );
}

export function ClientenPage() {
  return (
    <Page
      title="Cliënten"
      intro="Per cliënt de activiteiten, de planning en de gebruikersprofielen (spreektempo, wachttijd en knopuitleg)."
    />
  );
}

export function ApparatenPage() {
  return (
    <Page
      title="Apparaten"
      intro="De slingbags van je organisatie: koppelen aan een cliënt, zien wanneer ze voor het laatst contact hadden en instellingen versturen."
    />
  );
}

export function TrendsPage() {
  return (
    <Page
      title="Trends"
      intro="Hoe vaak en waarvoor de hulpknop wordt gebruikt, met een weekoverzicht per cliënt. Je ziet signalen, geen diagnoses."
    />
  );
}

export function NotFoundPage() {
  return (
    <section className="page">
      <h1>Pagina niet gevonden</h1>
      <p className="intro">
        Deze pagina bestaat niet. <Link to="/">Terug naar het begin</Link>
      </p>
    </section>
  );
}
