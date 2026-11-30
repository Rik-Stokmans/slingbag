// Alle sjablonen van de organisatie: zoeken, filteren op categorie en een nieuw sjabloon maken.
import { useMemo, useState } from "react";
import { Link } from "react-router";
import { useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { Badge, Field, LoadGate, PageHeader, ReadOnlyNote, Section } from "../../components/ui";
import { formatDate } from "../../lib/format";

export function SjablonenPage() {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  const [archived, setArchived] = useState(false);
  const templates = useLoad(() => api.GET("/v1/templates", { params: { query: archived ? { include_archived: true } : {} } }), [api, archived]);

  const categories = useMemo(
    () => [...new Set((templates.data?.items ?? []).map((t) => t.category).filter(Boolean))].sort((a, b) => a.localeCompare(b, "nl")),
    [templates.data],
  );

  const q = query.trim().toLowerCase();
  const visible = (templates.data?.items ?? []).filter(
    (t) =>
      (!category || t.category === category) &&
      (!q || t.title.toLowerCase().includes(q) || t.slug.includes(q) || (t.description ?? "").toLowerCase().includes(q)),
  );

  return (
    <section className="page">
      <PageHeader
        title="Sjablonen"
        intro="Activiteiten die je één keer goed beschrijft en daarna voor meer cliënten gebruikt. Elke wijziging wordt een nieuwe versie; cliënten kiezen zelf wanneer ze bijwerken."
        actions={
          canEdit && (
            <Link to="/sjablonen/nieuw" className="button">
              Nieuw sjabloon
            </Link>
          )
        }
      />
      {!canEdit && <ReadOnlyNote />}
      <Section title="Overzicht">
        <div className="filters" role="search">
          <Field label="Zoeken">
            {(p) => <input {...p} type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Bijvoorbeeld koffie" />}
          </Field>
          <Field label="Categorie">
            {(p) => (
              <select {...p} value={category} onChange={(e) => setCategory(e.target.value)}>
                <option value="">Alle categorieën</option>
                {categories.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            )}
          </Field>
          <label className="checkbox">
            <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} /> Ook gearchiveerde tonen
          </label>
        </div>
        <LoadGate state={templates}>
          {() =>
            visible.length === 0 ? (
              <p className="muted">{q || category ? "Geen sjablonen gevonden met deze zoekopdracht." : "Nog geen sjablonen. Maak het eerste sjabloon."}</p>
            ) : (
              <ul className="list" aria-label="Sjablonen">
                {visible.map((t) => (
                  <li key={t.id} className="list-item">
                    <div>
                      <Link to={`/sjablonen/${t.id}`}>
                        <strong>{t.title}</strong>
                      </Link>
                      {t.description && <div className="muted small">{t.description}</div>}
                    </div>
                    <div className="meta">
                      {t.category && <Badge tone="info">{t.category}</Badge>}
                      {t.archived_at && <Badge tone="let-op">Gearchiveerd</Badge>}
                      <span className="muted small">
                        Versie {t.latest_version} · sinds {formatDate(t.created_at)}
                      </span>
                    </div>
                  </li>
                ))}
              </ul>
            )
          }
        </LoadGate>
      </Section>
    </section>
  );
}
