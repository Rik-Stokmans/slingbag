// Nieuw sjabloon met de eerste versie.
import { useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate } from "react-router";
import { unwrap, useAction } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ContentEditor, cleanContent, emptyContent, withoutRecordings } from "../../components/ContentEditor";
import { ActionFeedback, Field, PageHeader, Section } from "../../components/ui";

export function slugFrom(title: string): string {
  return (
    title
      .toLowerCase()
      .normalize("NFD")
      .replace(/[\u0300-\u036f]/g, "")
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 32) || ""
  );
}

export function NieuwSjabloonPage() {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const navigate = useNavigate();
  const action = useAction();
  const [title, setTitle] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [category, setCategory] = useState("");
  const [description, setDescription] = useState("");
  const [content, setContent] = useState(emptyContent);

  if (!canEdit) return <Navigate to="/sjablonen" replace />;

  async function submit(event: FormEvent) {
    event.preventDefault();
    const created = await action.run(() =>
      unwrap(
        api.POST("/v1/templates", {
          body: {
            title,
            slug: slugTouched ? slug : slugFrom(title),
            ...(category ? { category } : {}),
            ...(description ? { description } : {}),
            content: withoutRecordings(cleanContent({ ...content, naam: content.naam || title })),
          },
        }),
      ),
    );
    if (created) navigate(`/sjablonen/${created.id}`, { state: { message: "Sjabloon gemaakt (versie 1)." } });
  }

  return (
    <section className="page">
      <PageHeader title="Nieuw sjabloon" intro={<Link to="/sjablonen">Terug naar alle sjablonen</Link>} />
      <form onSubmit={submit} noValidate>
        <Section title="Over het sjabloon">
          <div className="grid-2">
            <Field label="Titel" error={action.fields.title}>
              {(p) => <input {...p} value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={120} />}
            </Field>
            <Field label="Korte naam" hint="Kleine letters, cijfers en streepjes. Wordt het id op de slingbag." error={action.fields.slug}>
              {(p) => (
                <input
                  {...p}
                  value={slugTouched ? slug : slugFrom(title)}
                  onChange={(e) => {
                    setSlugTouched(true);
                    setSlug(e.target.value);
                  }}
                  pattern="[a-z0-9][a-z0-9_-]{0,31}"
                />
              )}
            </Field>
            <Field label="Categorie (optioneel)">
              {(p) => <input {...p} value={category} onChange={(e) => setCategory(e.target.value)} maxLength={40} list="categorieen" />}
            </Field>
            <datalist id="categorieen">
              <option value="Huishouden" />
              <option value="Bewegen" />
              <option value="Persoonlijke verzorging" />
              <option value="Ontspanning" />
            </datalist>
          </div>
          <Field label="Beschrijving (optioneel)">
            {(p) => <textarea {...p} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} maxLength={2000} />}
          </Field>
        </Section>
        <Section title="Inhoud (versie 1)">
          <ContentEditor value={content} onChange={setContent} errors={action.fields} />
        </Section>
        <ActionFeedback action={action} />
        <div className="actions">
          <button type="submit" disabled={action.busy}>
            {action.busy ? "Bezig…" : "Sjabloon maken"}
          </button>
          <Link to="/sjablonen" className="button secondary">
            Annuleren
          </Link>
        </div>
      </form>
    </section>
  );
}
