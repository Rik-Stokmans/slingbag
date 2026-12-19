import { Link } from "react-router";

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
