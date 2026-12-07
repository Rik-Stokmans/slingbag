// Eén cliënt met tabbladen: activiteiten, profielen, planning, instellingen, gesprekken en patronen.
import { Link, useParams, useSearchParams } from "react-router";
import { useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { LoadGate, PageHeader, ReadOnlyNote, Tabs } from "../../components/ui";
import { ActivitiesTab } from "./ActivitiesTab";
import { ConversationsTab } from "./ConversationsTab";
import { ProfilesTab } from "./ProfilesTab";
import { ScheduleTab } from "./ScheduleTab";
import { SettingsTab } from "./SettingsTab";
import { ClientPatterns } from "../trends/Patterns";

export function ClientDetailPage() {
  const { clientId = "" } = useParams();
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const [search, setSearch] = useSearchParams();
  const tab = search.get("tab") ?? "activiteiten";
  const client = useLoad(() => api.GET("/v1/clients/{clientId}", { params: { path: { clientId } } }), [api, clientId]);
  const locations = useLoad(() => api.GET("/v1/locations"), [api]);

  return (
    <section className="page">
      <LoadGate state={client}>
        {(c) => (
          <>
            <PageHeader
              title={c.display_name}
              intro={
                <>
                  <Link to="/clienten">Alle cliënten</Link> · {c.code}
                  {c.location_id && <> · {locations.data?.items.find((l) => l.id === c.location_id)?.name}</>}
                  {c.devices?.length ? (
                    <>
                      {" "}
                      · <Link to={`/apparaten?client=${c.id}`}>{c.devices.length === 1 ? "1 slingbag" : `${c.devices.length} slingbags`}</Link>
                    </>
                  ) : null}
                </>
              }
            />
            {!canEdit && <ReadOnlyNote />}
            <Tabs
              label="Onderdelen van de cliënt"
              selected={tab}
              onSelect={(id) => setSearch({ tab: id }, { replace: true })}
              items={[
                { id: "activiteiten", label: "Activiteiten", content: <ActivitiesTab clientId={c.id} /> },
                {
                  id: "profielen",
                  label: "Profielen",
                  content: <ProfilesTab client={c} onClientChange={(next) => client.setData(next)} />,
                },
                { id: "planning", label: "Planning", content: <ScheduleTab clientId={c.id} /> },
                {
                  id: "instellingen",
                  label: "Instellingen",
                  content: <SettingsTab client={c} onClientChange={(next) => client.setData(next)} />,
                },
                {
                  id: "gesprekken",
                  label: "Gesprekken",
                  content: <ConversationsTab client={c} onClientChange={(next) => client.setData(next)} />,
                },
                { id: "patronen", label: "Patronen en suggesties", content: <ClientPatterns clientId={c.id} /> },
              ]}
            />
          </>
        )}
      </LoadGate>
    </section>
  );
}
