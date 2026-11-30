// Transcripten van hulpknopgesprekken: standaard uit, per cliënt aan te zetten door een beheerder.
// Alleen beheerders en begeleiders zien dit onderdeel; elke keer dat iemand een transcript opent, legt de
// API dat vast in het auditlog. Transcripten gaan nooit naar de AI-weekoverzichten of de vraagbox.
import { useState } from "react";
import { aanvulling, DEFAULT_TRANSCRIPT_DAYS, type ClientMetAanvulling, type Transcript } from "../../api/aanvullingen";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, LoadGate, Section } from "../../components/ui";
import { formatDate, formatDateTime } from "../../lib/format";

interface Props {
  client: ClientMetAanvulling;
  onClientChange: (client: ClientMetAanvulling) => void;
}

const speakerLabels: Record<Transcript["lines"][number]["speaker"], string> = { client: "Cliënt", slingbag: "Slingbag" };

export function TranscriptsSection({ client, onClientChange }: Props) {
  const { canEdit, isAdmin } = usePermissions();
  // Alleen lezen ziet niets van transcripten, ook de instelling niet.
  if (!canEdit) return null;
  return (
    <Section title="Transcripten">
      <Explanation clientName={client.display_name} />
      {isAdmin ? (
        <SharingSwitch client={client} onClientChange={onClientChange} />
      ) : (
        <p>
          Transcripten delen staat <strong>{client.transcripten_delen ? "aan" : "uit"}</strong> voor {client.display_name}. Alleen een
          beheerder kan dit wijzigen.
        </p>
      )}
      <TranscriptViewer clientId={client.id} />
    </Section>
  );
}

function Explanation({ clientName }: { clientName: string }) {
  const { api } = useAuth();
  const settings = useLoad(() => aanvulling(api).GET("/v1/ai/settings"), [api]);
  const days = settings.data?.transcript_bewaartermijn_dagen ?? DEFAULT_TRANSCRIPT_DAYS;
  return (
    <div className="stack small">
      <p>
        Met ‘Transcripten delen’ stuurt de slingbag na elk hulpknopgesprek ook de letterlijke tekst naar de cloud: wat {clientName}{" "}
        zei en wat de slingbag antwoordde. Zonder deze instelling krijgt de cloud alleen de korte samenvatting hieronder.
      </p>
      <ul>
        <li>Standaard staat dit uit. Alleen een beheerder zet het per cliënt aan of uit, en dat wordt vastgelegd in het auditlog.</li>
        <li>Transcripten worden na {days} dagen automatisch verwijderd.</li>
        <li>Alleen beheerders en begeleiders kunnen transcripten lezen. Elke keer dat iemand een transcript opent, staat in het auditlog.</li>
        <li>Transcripten worden nooit gebruikt voor de AI-weekoverzichten of de vraagbox.</li>
      </ul>
    </div>
  );
}

function SharingSwitch({ client, onClientChange }: Props) {
  const { api } = useAuth();
  const action = useAction();
  const [asking, setAsking] = useState(false);
  const on = Boolean(client.transcripten_delen);

  async function change(next: boolean) {
    setAsking(false);
    const updated = await action.run(
      () =>
        unwrap(
          aanvulling(api).PATCH("/v1/clients/{clientId}", {
            params: { path: { clientId: client.id } },
            body: { transcripten_delen: next },
          }),
        ),
      next
        ? `Transcripten delen staat nu aan voor ${client.display_name}. Dit is vastgelegd in het auditlog.`
        : `Transcripten delen staat nu uit voor ${client.display_name}. Er komen geen nieuwe transcripten meer bij.`,
    );
    if (updated) onClientChange(updated);
  }

  return (
    <div className="stack">
      <label className="checkbox">
        <input
          type="checkbox"
          role="switch"
          checked={on || asking}
          disabled={action.busy}
          onChange={(e) => {
            // Aanzetten vraagt eerst om een bevestiging; uitzetten gebeurt meteen.
            if (e.target.checked) setAsking(true);
            else if (asking) setAsking(false);
            else void change(false);
          }}
        />
        Transcripten delen
      </label>
      {asking && (
        <span className="confirm" role="group" aria-label={`Transcripten delen aanzetten voor ${client.display_name}?`}>
          <span>Transcripten delen aanzetten voor {client.display_name}?</span>
          <button type="button" onClick={() => void change(true)}>
            Ja, aanzetten
          </button>
          <button type="button" className="secondary" onClick={() => setAsking(false)}>
            Annuleren
          </button>
        </span>
      )}
      <ActionFeedback action={action} />
    </div>
  );
}

function TranscriptViewer({ clientId }: { clientId: string }) {
  const { api } = useAuth();
  const list = useLoad(
    () => aanvulling(api).GET("/v1/clients/{clientId}/transcripts", { params: { path: { clientId }, query: { limit: 20 } } }),
    [api, clientId],
  );
  const open = useAction();
  const [current, setCurrent] = useState<Transcript | null>(null);

  async function read(transcriptId: string) {
    const transcript = await open.run(() =>
      unwrap(aanvulling(api).GET("/v1/clients/{clientId}/transcripts/{transcriptId}", { params: { path: { clientId, transcriptId } } })),
    );
    if (transcript) setCurrent(transcript);
  }

  return (
    <div className="stack">
      <h3>Gedeelde transcripten</h3>
      <p className="warning small" role="note">
        Elke keer dat je een transcript opent, wordt dat met je naam vastgelegd in het auditlog.
      </p>
      <LoadGate state={list}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Er zijn geen gedeelde transcripten.</p>
          ) : (
            <ul className="list" aria-label="Gedeelde transcripten">
              {data.items.map((t) => (
                <li key={t.id} className="list-item">
                  <div>
                    <strong>{formatDateTime(t.started_at)}</strong>
                    <p className="muted small">
                      {t.turns} beurten · wordt verwijderd op {formatDate(t.expires_at)}
                    </p>
                  </div>
                  <button type="button" className="secondary" onClick={() => void read(t.id)} disabled={open.busy}>
                    Transcript openen
                  </button>
                </li>
              ))}
            </ul>
          )
        }
      </LoadGate>
      <ActionFeedback action={open} />
      {current && (
        <div className="card transcript">
          <div className="card-header">
            <h4>Transcript van {formatDateTime(current.started_at)}</h4>
            <button type="button" className="secondary" onClick={() => setCurrent(null)}>
              Sluiten
            </button>
          </div>
          <ol className="chat" aria-label={`Transcript van ${formatDateTime(current.started_at)}`}>
            {current.lines.map((line, i) => (
              <li key={i}>
                <p className={line.speaker === "client" ? "chat-question" : "chat-answer"}>
                  <strong>{speakerLabels[line.speaker]}: </strong>
                  {line.text}
                </p>
              </li>
            ))}
          </ol>
        </div>
      )}
    </div>
  );
}
