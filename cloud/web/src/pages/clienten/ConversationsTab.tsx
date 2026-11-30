// Samenvattingen van hulpknopgesprekken. Nooit transcripties: die blijven op de slingbag.
import { useState } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { Badge, LoadGate } from "../../components/ui";
import { categoryLabels, formatDateTime, formatDuration, outcomeLabels } from "../../lib/format";

export function ConversationsTab({ clientId }: { clientId: string }) {
  const { api } = useAuth();
  const first = useLoad(
    () => api.GET("/v1/clients/{clientId}/conversations", { params: { path: { clientId }, query: { limit: 20 } } }),
    [api, clientId],
  );
  const [more, setMore] = useState<Schemas["StoredConversationSummary"][]>([]);
  const [cursor, setCursor] = useState<string | null | undefined>(undefined);
  const nextCursor = cursor === undefined ? first.data?.next_cursor : cursor;

  async function loadMore() {
    if (!nextCursor) return;
    const page = await unwrap(api.GET("/v1/clients/{clientId}/conversations", { params: { path: { clientId }, query: { limit: 20, cursor: nextCursor } } }));
    setMore((m) => [...m, ...page.items]);
    setCursor(page.next_cursor ?? null);
  }

  return (
    <div className="stack">
      <p className="muted">
        Per gesprek alleen een korte samenvatting zonder namen. Wat er letterlijk is gezegd en de herinneringen van de
        assistent blijven op de slingbag.
      </p>
      <LoadGate state={first}>
        {(data) => {
          const items = [...data.items, ...more];
          return items.length === 0 ? (
            <p className="notice">Nog geen hulpknopgesprekken.</p>
          ) : (
            <>
              <ul className="list">
                {items.map((c) => (
                  <li key={c.id} className="list-item conversation">
                    <div>
                      <div className="meta">
                        <strong>{categoryLabels[c.category] ?? c.category}</strong>
                        <Badge tone={c.outcome === "opgelost" || c.outcome === "activiteit_gestart" ? "goed" : "neutraal"}>
                          {outcomeLabels[c.outcome] ?? c.outcome}
                        </Badge>
                        {c.urgent && <Badge tone="fout">Met spoed</Badge>}
                      </div>
                      <p>{c.text}</p>
                      <p className="muted small">
                        {formatDateTime(c.started_at)} · {formatDuration(c.duration_s)} · {c.turns} beurten
                        {c.misunderstandings > 0 && ` · ${c.misunderstandings}× niet verstaan`}
                      </p>
                    </div>
                  </li>
                ))}
              </ul>
              {nextCursor && (
                <button type="button" className="secondary" onClick={() => void loadMore()}>
                  Meer laden
                </button>
              )}
            </>
          );
        }}
      </LoadGate>
    </div>
  );
}
