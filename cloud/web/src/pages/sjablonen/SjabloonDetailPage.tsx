// Eén sjabloon: gegevens, editor voor een nieuwe versie (publiceren) en de lijst met versies.
import { useEffect, useState, type FormEvent } from "react";
import { Link, useLocation, useParams } from "react-router";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ContentEditor, ContentView, cleanContent, withoutRecordings } from "../../components/ContentEditor";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate, PageHeader, ReadOnlyNote, Section, SuccessMessage } from "../../components/ui";
import { formatDateTime } from "../../lib/format";

type Content = Schemas["ActivityContent"];

export function SjabloonDetailPage() {
  const { templateId = "" } = useParams();
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const location = useLocation();
  const flash = (location.state as { message?: string } | null)?.message;
  const template = useLoad(() => api.GET("/v1/templates/{templateId}", { params: { path: { templateId } } }), [api, templateId]);
  const versions = useLoad(() => api.GET("/v1/templates/{templateId}/versions", { params: { path: { templateId } } }), [api, templateId]);
  const [draft, setDraft] = useState<Content | null>(null);
  const [basedOn, setBasedOn] = useState<number | null>(null);
  const [note, setNote] = useState("");
  const publish = useAction();
  const meta = useAction();
  const [editMeta, setEditMeta] = useState<Schemas["TemplateUpdate"] | null>(null);

  useEffect(() => {
    if (template.data && draft === null) {
      setDraft(structuredClone(template.data.latest.content));
      setBasedOn(template.data.latest.version);
    }
  }, [template.data, draft]);

  const dirty = template.data && draft ? JSON.stringify(cleanContent(draft)) !== JSON.stringify(cleanContent(template.data.latest.content)) : false;

  async function submitVersion(event: FormEvent) {
    event.preventDefault();
    if (!draft || !template.data) return;
    const next = template.data.latest_version + 1;
    const created = await publish.run(
      () =>
        unwrap(
          api.POST("/v1/templates/{templateId}/versions", {
            params: { path: { templateId } },
            body: { content: withoutRecordings(cleanContent(draft)), ...(note.trim() ? { change_note: note.trim() } : {}) },
          }),
        ),
      `Versie ${next} is gepubliceerd. Cliënten met dit sjabloon zien nu ‘update beschikbaar’.`,
    );
    if (created) {
      setNote("");
      setDraft(structuredClone(created.content));
      setBasedOn(created.version);
      await Promise.all([template.reload(), versions.reload()]);
    }
  }

  async function saveMeta(event: FormEvent) {
    event.preventDefault();
    if (!editMeta) return;
    const updated = await meta.run(
      () => unwrap(api.PATCH("/v1/templates/{templateId}", { params: { path: { templateId } }, body: editMeta })),
      "Gegevens opgeslagen.",
    );
    if (updated) {
      setEditMeta(null);
      await template.reload();
    }
  }

  async function archive() {
    const ok = await meta.run(
      () => unwrap(api.POST("/v1/templates/{templateId}/archive", { params: { path: { templateId } } })),
      "Sjabloon gearchiveerd. Cliënten die het gebruiken, houden hun versie.",
    );
    if (ok) await template.reload();
  }

  return (
    <section className="page">
      <LoadGate state={template}>
        {(t) => (
          <>
            <PageHeader
              title={t.title}
              intro={
                <>
                  <Link to="/sjablonen">Alle sjablonen</Link> · versie {t.latest_version}
                  {t.category && <> · {t.category}</>}
                </>
              }
              actions={t.archived_at && <Badge tone="let-op">Gearchiveerd</Badge>}
            />
            {flash && <SuccessMessage>{flash}</SuccessMessage>}
            {!canEdit && <ReadOnlyNote />}

            <Section
              title="Over dit sjabloon"
              actions={
                canEdit &&
                !editMeta && (
                  <>
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => setEditMeta({ title: t.title, description: t.description ?? "", category: t.category })}
                    >
                      Gegevens wijzigen
                    </button>
                    {!t.archived_at && (
                      <ConfirmButton label="Archiveren" confirmLabel="Ja, archiveren" question="Sjabloon archiveren?" onConfirm={archive} />
                    )}
                  </>
                )
              }
            >
              {editMeta ? (
                <form onSubmit={saveMeta} className="inline-form" aria-label="Gegevens van het sjabloon">
                  <div className="grid-2">
                    <Field label="Titel" error={meta.fields.title}>
                      {(p) => <input {...p} value={editMeta.title ?? ""} onChange={(e) => setEditMeta({ ...editMeta, title: e.target.value })} />}
                    </Field>
                    <Field label="Categorie">
                      {(p) => <input {...p} value={editMeta.category ?? ""} onChange={(e) => setEditMeta({ ...editMeta, category: e.target.value })} />}
                    </Field>
                  </div>
                  <Field label="Beschrijving">
                    {(p) => (
                      <textarea {...p} rows={2} value={editMeta.description ?? ""} onChange={(e) => setEditMeta({ ...editMeta, description: e.target.value })} />
                    )}
                  </Field>
                  <div className="actions">
                    <button type="submit" disabled={meta.busy}>
                      Opslaan
                    </button>
                    <button type="button" className="secondary" onClick={() => setEditMeta(null)}>
                      Annuleren
                    </button>
                  </div>
                </form>
              ) : (
                <>
                  <p>{t.description || <span className="muted">Geen beschrijving.</span>}</p>
                  <p className="muted">
                    {t.clients_using
                      ? `${t.clients_using} ${t.clients_using === 1 ? "cliëntactiviteit gebruikt" : "cliëntactiviteiten gebruiken"} dit sjabloon.`
                      : "Nog geen cliënt gebruikt dit sjabloon."}
                  </p>
                </>
              )}
              <ActionFeedback action={meta} />
            </Section>

            {canEdit && draft && !t.archived_at ? (
              <Section title={`Nieuwe versie maken (wordt versie ${t.latest_version + 1})`}>
                <p className="muted">
                  Je werkt verder vanaf versie {basedOn}. Publiceren maakt een nieuwe, onveranderlijke versie. Cliënten blijven
                  op hun huidige versie tot iemand ‘bijwerken’ kiest; hun eigen aanpassingen blijven dan behouden.
                </p>
                <form onSubmit={submitVersion} noValidate>
                  <ContentEditor value={draft} onChange={setDraft} errors={publish.fields} />
                  <Field label="Wat is er veranderd? (optioneel)" hint="Dit zien collega's bij ‘update beschikbaar’.">
                    {(p) => <input {...p} value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} />}
                  </Field>
                  <ActionFeedback action={publish} />
                  <div className="actions">
                    <button type="submit" disabled={publish.busy || !dirty}>
                      Publiceren als versie {t.latest_version + 1}
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      disabled={!dirty}
                      onClick={() => {
                        setDraft(structuredClone(t.latest.content));
                        setBasedOn(t.latest.version);
                      }}
                    >
                      Wijzigingen weggooien
                    </button>
                  </div>
                  {!dirty && <p className="muted">Pas iets aan om een nieuwe versie te kunnen publiceren.</p>}
                </form>
              </Section>
            ) : (
              <Section title={`Inhoud van versie ${t.latest_version}`}>
                <h3>{t.latest.content.naam}</h3>
                <ContentView content={t.latest.content} />
              </Section>
            )}

            <Section title="Versies">
              <LoadGate state={versions}>
                {(data) => (
                  <ol className="versions" reversed>
                    {data.items.map((v) => (
                      <li key={v.id}>
                        <details>
                          <summary>
                            <strong>Versie {v.version}</strong> · {formatDateTime(v.created_at)}
                            {v.change_note && <> · {v.change_note}</>}
                            {v.version === t.latest_version && (
                              <>
                                {" "}
                                <Badge tone="goed">Nieuwste</Badge>
                              </>
                            )}
                          </summary>
                          <ContentView content={v.content} />
                          {canEdit && !t.archived_at && v.version !== basedOn && (
                            <button
                              type="button"
                              className="secondary"
                              onClick={() => {
                                setDraft(structuredClone(v.content));
                                setBasedOn(v.version);
                              }}
                            >
                              Als basis voor een nieuwe versie gebruiken
                            </button>
                          )}
                        </details>
                      </li>
                    ))}
                  </ol>
                )}
              </LoadGate>
            </Section>
          </>
        )}
      </LoadGate>
    </section>
  );
}
