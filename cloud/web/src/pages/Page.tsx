import type { ReactNode } from "react";

/** Gedeelde opmaak van een lege pagina; vervang de melding door echte inhoud. */
export function Page({ title, intro, children }: { title: string; intro: string; children?: ReactNode }) {
  return (
    <section className="page">
      <h1>{title}</h1>
      <p className="intro">{intro}</p>
      {children ?? <p className="notice">Dit onderdeel bouwen we nog. Hier komt straks de lijst met gegevens.</p>}
    </section>
  );
}
