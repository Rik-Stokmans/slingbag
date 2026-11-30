-- 0001_schema.sql: het volledige schema van het slingbag-platform.
--
-- Uitgangspunten
-- * Elke tabel met gegevens van een organisatie heeft een kolom org_id en Row-Level Security.
-- * De API logt in als een rol die lid is van slingbag_app (geen eigenaar, geen superuser),
--   zodat RLS altijd geldt. Per verzoek zet internal/platform/db binnen de transactie:
--     set_config('app.org_id', …, true), set_config('app.user_id', …, true), set_config('app.role', …, true)
--   (gelijk aan SET LOCAL). Zonder app.org_id ziet de app-rol niets.
-- * Een paar SECURITY DEFINER-functies zoeken iets op vóórdat de organisatie bekend is
--   (inloggen, apparaat-authenticatie, koppelcode). Ze geven alleen het minimum terug.
-- * Geen transcripties van gesprekken: alleen een gestructureerde samenvatting per gesprek.
--
-- Deze migratie draait als eigenaar van het schema (MIGRATE_DATABASE_URL), in één transactie.

-- ---------------------------------------------------------------------------
-- Rol en hulpfuncties
-- ---------------------------------------------------------------------------

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'slingbag_app') THEN
        CREATE ROLE slingbag_app NOLOGIN;
    END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO slingbag_app;

CREATE FUNCTION app_current_org() RETURNS uuid
    LANGUAGE sql STABLE
    AS $$ SELECT nullif(current_setting('app.org_id', true), '')::uuid $$;

CREATE FUNCTION app_current_user() RETURNS uuid
    LANGUAGE sql STABLE
    AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$;

CREATE FUNCTION app_current_role() RETURNS text
    LANGUAGE sql STABLE
    AS $$ SELECT nullif(current_setting('app.role', true), '') $$;

-- Werkt updated_at bij.
CREATE FUNCTION app_touch_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$ BEGIN NEW.updated_at := now(); RETURN NEW; END $$;

-- Weigert wijzigen en verwijderen (onveranderlijke tabellen). Verwijderen als gevolg van
-- ON DELETE CASCADE (bijvoorbeeld een hele organisatie wissen) mag wel: dan is de triggerdiepte > 1.
CREATE FUNCTION app_forbid_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        IF TG_OP = 'DELETE' AND pg_trigger_depth() > 1 THEN
            RETURN OLD;
        END IF;
        RAISE EXCEPTION '% is onveranderlijk', TG_TABLE_NAME USING ERRCODE = 'insufficient_privilege';
    END
    $$;

-- ---------------------------------------------------------------------------
-- Organisaties, locaties, medewerkers
-- ---------------------------------------------------------------------------

CREATE TABLE organisations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    slug        text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz
);

CREATE TABLE locations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id      uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    address     text CHECK (length(address) <= 300),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz,
    UNIQUE (org_id, id)
);

-- Medewerkers zijn personen; ze kunnen lid zijn van meer organisaties.
CREATE TABLE users (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    oidc_issuer  text NOT NULL,
    oidc_subject text NOT NULL,
    email        text CHECK (length(email) <= 254),
    display_name text NOT NULL DEFAULT '' CHECK (length(display_name) <= 120),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (oidc_issuer, oidc_subject)
);

CREATE TABLE memberships (
    org_id      uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('admin', 'begeleider', 'alleen_lezen')),
    location_id uuid,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, user_id),
    FOREIGN KEY (org_id, location_id) REFERENCES locations (org_id, id)
);
CREATE INDEX memberships_user ON memberships (user_id);

-- ---------------------------------------------------------------------------
-- Cliënten en profielen
-- ---------------------------------------------------------------------------

-- Een cliënt heeft een pseudoniem code (bijv. "C-0042") en een weergavenaam voor medewerkers.
CREATE TABLE clients (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id            uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    location_id       uuid,
    code              text NOT NULL CHECK (code ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$'),
    display_name      text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 120),
    language          text NOT NULL DEFAULT 'nl' CHECK (language IN ('nl', 'en')),
    active_profile_id uuid,
    volume            smallint NOT NULL DEFAULT 70 CHECK (volume BETWEEN 0 AND 100),
    led_mode          text NOT NULL DEFAULT 'normaal' CHECK (led_mode IN ('normaal', 'discreet', 'uit')),
    -- tijden in config.json: {uitstel_min, pauze_max_min, sessie_max_min}
    timing            jsonb NOT NULL DEFAULT '{"uitstel_min": 15, "pauze_max_min": 30, "sessie_max_min": 90}',
    -- hulpknop.gebruiker zonder naam: {aanspreekvorm, over, noodplan}; de naam komt uit display_name.
    help_profile      jsonb NOT NULL DEFAULT '{}',
    -- hulpknop.begeleider: {naam, relatie, bereikbaar, tijden[]}
    caretaker         jsonb NOT NULL DEFAULT '{}',
    -- overige hulpknopinstellingen voor deze cliënt (actief, stilte_s, …)
    help_settings     jsonb NOT NULL DEFAULT '{}',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    archived_at       timestamptz,
    UNIQUE (org_id, code),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, location_id) REFERENCES locations (org_id, id),
    CHECK (jsonb_typeof(timing) = 'object' AND jsonb_typeof(help_profile) = 'object'
           AND jsonb_typeof(caretaker) = 'object' AND jsonb_typeof(help_settings) = 'object')
);

-- Gebruikersprofielen (config.json: profielen[]). key wordt het id op de Pi.
CREATE TABLE profiles (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id             uuid NOT NULL,
    client_id          uuid NOT NULL,
    key                text NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
    name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
    speech_rate        numeric(3, 2) NOT NULL DEFAULT 1.0 CHECK (speech_rate BETWEEN 0.7 AND 1.3),
    answer_wait_s      integer NOT NULL DEFAULT 60 CHECK (answer_wait_s BETWEEN 10 AND 600),
    button_explanation boolean NOT NULL DEFAULT true,
    short_steps        boolean NOT NULL DEFAULT false,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (client_id, key),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);

ALTER TABLE clients
    ADD CONSTRAINT clients_active_profile_fk FOREIGN KEY (org_id, active_profile_id)
        REFERENCES profiles (org_id, id) DEFERRABLE INITIALLY DEFERRED;

-- ---------------------------------------------------------------------------
-- Sjablonen en activiteiten per cliënt
-- ---------------------------------------------------------------------------

CREATE TABLE activity_templates (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id         uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    slug           text NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    title          text NOT NULL CHECK (length(title) BETWEEN 1 AND 120),
    description    text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
    category       text NOT NULL DEFAULT 'overig' CHECK (length(category) <= 40),
    latest_version integer NOT NULL DEFAULT 0 CHECK (latest_version >= 0),
    created_by     uuid REFERENCES users (id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    archived_at    timestamptz,
    UNIQUE (org_id, slug),
    UNIQUE (org_id, id)
);

-- Onveranderlijke versies van een sjabloon. content volgt een activiteit in config.json zonder id:
-- {naam, uitnodiging{tekst,opname}, stappen[{tekst,opname,kort?}], afsluiting?, en?}
CREATE TABLE template_versions (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id      uuid NOT NULL,
    template_id uuid NOT NULL,
    version     integer NOT NULL CHECK (version >= 1),
    content     jsonb NOT NULL CHECK (jsonb_typeof(content) = 'object'
                                      AND jsonb_typeof(content -> 'stappen') = 'array'
                                      AND jsonb_array_length(content -> 'stappen') >= 1),
    change_note text NOT NULL DEFAULT '' CHECK (length(change_note) <= 500),
    created_by  uuid REFERENCES users (id),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (template_id, version),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, template_id) REFERENCES activity_templates (org_id, id) ON DELETE CASCADE
);
CREATE TRIGGER template_versions_immutable BEFORE UPDATE OR DELETE ON template_versions
    FOR EACH ROW EXECUTE FUNCTION app_forbid_change();

-- Een activiteit voor één cliënt: vastgepind op een sjabloonversie, met eigen aanpassingen.
-- overrides is een gedeeltelijke activiteit (bijv. {"stappen": [...]} of {"naam": "…"}) die over
-- content heen gaat. key wordt het activiteit-id op de Pi.
CREATE TABLE client_activities (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id              uuid NOT NULL,
    client_id           uuid NOT NULL,
    template_id         uuid NOT NULL,
    template_version_id uuid NOT NULL,
    key                 text NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
    overrides           jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(overrides) = 'object'),
    enabled             boolean NOT NULL DEFAULT true,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (client_id, key),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, template_id) REFERENCES activity_templates (org_id, id),
    FOREIGN KEY (org_id, template_version_id) REFERENCES template_versions (org_id, id)
);

-- Of er een nieuwere sjabloonversie is dan de vastgepinde ("update beschikbaar").
CREATE VIEW client_activity_status WITH (security_invoker = true) AS
SELECT ca.id AS client_activity_id,
       ca.org_id,
       ca.client_id,
       tv.version AS pinned_version,
       t.latest_version,
       t.latest_version > tv.version AS update_available
FROM client_activities ca
JOIN template_versions tv ON tv.id = ca.template_version_id
JOIN activity_templates t ON t.id = ca.template_id;

-- Planning (config.json: planning[]).
CREATE TABLE schedules (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id             uuid NOT NULL,
    client_id          uuid NOT NULL,
    client_activity_id uuid NOT NULL,
    key                text NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
    time_of_day        text NOT NULL CHECK (time_of_day ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    days               smallint[] NOT NULL CHECK (cardinality(days) BETWEEN 1 AND 7 AND days <@ ARRAY[1,2,3,4,5,6,7]::smallint[]),
    active             boolean NOT NULL DEFAULT true,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (client_id, key),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, client_activity_id) REFERENCES client_activities (org_id, id) ON DELETE CASCADE
);

-- ---------------------------------------------------------------------------
-- Apparaten, koppelen, instellingenpakketten
-- ---------------------------------------------------------------------------

CREATE TABLE devices (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id           uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    client_id        uuid,
    name             text NOT NULL DEFAULT 'Slingbag' CHECK (length(name) BETWEEN 1 AND 60),
    public_key       bytea NOT NULL UNIQUE CHECK (length(public_key) = 32),
    key_fingerprint  text NOT NULL CHECK (key_fingerprint ~ '^[0-9a-f]{16}$'),
    device_info      jsonb NOT NULL DEFAULT '{}',
    software_version text,
    last_status      jsonb,
    last_seen_at     timestamptz,
    last_seen_via    text CHECK (last_seen_via IN ('direct', 'relay')),
    settings_version bigint NOT NULL DEFAULT 0,      -- laatst uitgegeven versie
    applied_version  bigint NOT NULL DEFAULT 0,      -- laatst door het apparaat bevestigde versie
    event_ack_seq    bigint NOT NULL DEFAULT 0,      -- hoogste aaneengesloten ontvangen seq
    paired_at        timestamptz NOT NULL DEFAULT now(),
    revoked_at       timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id)
);
CREATE INDEX devices_client ON devices (client_id) WHERE revoked_at IS NULL;

-- Koppelcodes: kort geldig en eenmalig. Alleen de SHA-256 van de genormaliseerde code wordt bewaard.
CREATE TABLE pairing_codes (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id     uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    client_id  uuid NOT NULL,
    code_hash  bytea NOT NULL UNIQUE CHECK (length(code_hash) = 32),
    created_by uuid REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    device_id  uuid,
    CHECK (expires_at > created_at),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id)
);

-- Ondertekende instellingenpakketten, oplopend per apparaat. package is het volledige
-- ondertekende JSON-object zoals het naar het apparaat gaat (precies deze bytes).
CREATE TABLE settings_packages (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id          uuid NOT NULL,
    device_id       uuid NOT NULL,
    version         bigint NOT NULL CHECK (version >= 1),
    issued_at       timestamptz NOT NULL,
    payload         jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    package         text NOT NULL,
    key_id          text NOT NULL,
    signature       text NOT NULL,
    created_by      uuid REFERENCES users (id),
    acknowledged_at timestamptz,
    rejected_reason text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, version),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE
);
CREATE TRIGGER settings_packages_no_delete BEFORE DELETE ON settings_packages
    FOR EACH ROW EXECUTE FUNCTION app_forbid_change();

-- ---------------------------------------------------------------------------
-- Gebeurtenissen, gesprekssamenvattingen, opdrachten
-- ---------------------------------------------------------------------------

-- Logboekgebeurtenissen van het apparaat; idempotent op (device_id, seq).
CREATE TABLE device_events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      uuid NOT NULL,
    device_id   uuid NOT NULL,
    client_id   uuid,
    seq         bigint NOT NULL CHECK (seq >= 1),
    ts          timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    type        text NOT NULL CHECK (type ~ '^[a-z][a-z0-9_]{0,39}$'),
    session     text NOT NULL DEFAULT '' CHECK (length(session) <= 40),
    state       text NOT NULL DEFAULT '' CHECK (length(state) <= 40),
    activity    text NOT NULL DEFAULT '' CHECK (length(activity) <= 40),
    step        integer CHECK (step >= 0),
    detail      text NOT NULL DEFAULT '' CHECK (length(detail) <= 500),
    via         text NOT NULL DEFAULT 'direct' CHECK (via IN ('direct', 'relay')),
    UNIQUE (device_id, seq),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE
);
CREATE INDEX device_events_client_ts ON device_events (org_id, client_id, ts);
CREATE INDEX device_events_type_ts ON device_events (org_id, type, ts);

-- Eén gestructureerde samenvatting per hulpknopgesprek. Nooit een transcriptie of namen.
CREATE TABLE conversation_summaries (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id            uuid NOT NULL,
    device_id         uuid NOT NULL,
    client_id         uuid,
    seq               bigint NOT NULL,
    started_at        timestamptz NOT NULL,
    duration_s        integer NOT NULL CHECK (duration_s BETWEEN 0 AND 7200),
    category          text NOT NULL CHECK (category IN ('activiteit', 'orientatie', 'herinnering', 'gezelschap',
                                                         'praktisch', 'gezondheid', 'onrust', 'begeleider',
                                                         'technisch', 'overig')),
    outcome           text NOT NULL CHECK (outcome IN ('opgelost', 'activiteit_gestart', 'begeleider_ingeschakeld',
                                                        'doorverwezen_noodplan', 'afgebroken', 'niet_begrepen',
                                                        'technische_fout')),
    urgent            boolean NOT NULL DEFAULT false,
    turns             integer NOT NULL CHECK (turns BETWEEN 0 AND 500),
    misunderstandings integer NOT NULL DEFAULT 0 CHECK (misunderstandings BETWEEN 0 AND 500),
    summary           text NOT NULL DEFAULT '' CHECK (length(summary) <= 300),
    created_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, seq),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE
);
CREATE INDEX conversation_summaries_client ON conversation_summaries (org_id, client_id, started_at);

-- Live-opdrachten; id is het cmd_id uit het ondertekende token.
CREATE TABLE device_commands (
    id            uuid PRIMARY KEY,
    org_id        uuid NOT NULL,
    device_id     uuid NOT NULL,
    command       text NOT NULL CHECK (command IN ('volume', 'hulp_begeleider', 'profiel', 'uitnodigen', 'stop')),
    args          jsonb NOT NULL DEFAULT '{}',
    issued_by     uuid REFERENCES users (id),
    issued_at     timestamptz NOT NULL,
    expires_at    timestamptz NOT NULL,
    delivered_via text CHECK (delivered_via IN ('websocket', 'relay')),
    acked_at      timestamptz,
    result        text CHECK (result IN ('ok', 'fout', 'verlopen', 'geweigerd')),
    message       text CHECK (length(message) <= 300),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE
);
CREATE INDEX device_commands_device ON device_commands (device_id, issued_at);

-- ---------------------------------------------------------------------------
-- Trends
-- ---------------------------------------------------------------------------

-- AI-weekoverzicht per cliënt: signalen, geen diagnoses.
CREATE TABLE trend_digests (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id       uuid NOT NULL,
    client_id    uuid NOT NULL,
    period_start date NOT NULL,
    period_end   date NOT NULL,
    status       text NOT NULL DEFAULT 'klaar' CHECK (status IN ('bezig', 'klaar', 'mislukt')),
    model        text,
    -- {samenvatting, signalen[{soort, tekst, onderbouwing[]}], cijfers{…}}
    content      jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (period_end >= period_start),
    UNIQUE (client_id, period_start),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);

-- Vragen in de vraagbox van de trendomgeving, met de gebruikte vaste querytools.
CREATE TABLE trend_questions (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id     uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    user_id    uuid REFERENCES users (id),
    client_id  uuid,
    question   text NOT NULL CHECK (length(question) BETWEEN 1 AND 1000),
    answer     text,
    tool_calls jsonb NOT NULL DEFAULT '[]',
    model      text,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);

-- ---------------------------------------------------------------------------
-- AI-gateway
-- ---------------------------------------------------------------------------

CREATE TABLE org_ai_settings (
    org_id              uuid PRIMARY KEY REFERENCES organisations (id) ON DELETE CASCADE,
    chat_model          text NOT NULL DEFAULT 'anthropic/claude-sonnet-5.5',
    memory_model        text NOT NULL DEFAULT 'anthropic/claude-sonnet-5.5',
    transcription_model text NOT NULL DEFAULT 'mistralai/voxtral-mini-transcribe-3-0',
    speech_model        text NOT NULL DEFAULT 'google/gemini-3.8-flash-lite-tts',
    speech_voice        text NOT NULL DEFAULT 'Achird',
    trends_model        text NOT NULL DEFAULT 'anthropic/claude-sonnet-5.5',
    reasoning_effort    text NOT NULL DEFAULT 'low' CHECK (reasoning_effort IN ('minimal', 'low', 'medium', 'high')),
    -- Alleen aanbieders zonder opslag; staat vast aan.
    zdr_only            boolean NOT NULL DEFAULT true CHECK (zdr_only),
    monthly_budget_eur  numeric(10, 2) CHECK (monthly_budget_eur >= 0),
    updated_by          uuid REFERENCES users (id),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (chat_model ~ '^[a-z0-9~][a-z0-9._~:/-]{2,99}$' AND memory_model ~ '^[a-z0-9~][a-z0-9._~:/-]{2,99}$'
           AND transcription_model ~ '^[a-z0-9~][a-z0-9._~:/-]{2,99}$' AND speech_model ~ '^[a-z0-9~][a-z0-9._~:/-]{2,99}$'
           AND trends_model ~ '^[a-z0-9~][a-z0-9._~:/-]{2,99}$')
);

-- Kosten per AI-aanroep. Geen inhoud van prompts of antwoorden.
CREATE TABLE ai_usage (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id        uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    device_id     uuid,
    client_id     uuid,
    user_id       uuid REFERENCES users (id),
    purpose       text NOT NULL CHECK (purpose IN ('gesprek', 'transcriptie', 'spraak', 'geheugen', 'vulzin',
                                                   'trends_overzicht', 'trends_vraag')),
    model         text NOT NULL,
    provider      text,
    generation_id text,
    input_tokens  integer CHECK (input_tokens >= 0),
    output_tokens integer CHECK (output_tokens >= 0),
    audio_ms      integer CHECK (audio_ms >= 0),
    characters    integer CHECK (characters >= 0),
    cost_usd      numeric(12, 6) NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
    latency_ms    integer CHECK (latency_ms >= 0),
    status        text NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'fout', 'afgebroken')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id)
);
CREATE INDEX ai_usage_org_time ON ai_usage (org_id, created_at);

-- ---------------------------------------------------------------------------
-- Auditlog (alleen toevoegen)
-- ---------------------------------------------------------------------------

CREATE TABLE audit_log (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id          uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    actor_user_id   uuid,
    actor_device_id uuid,
    action          text NOT NULL CHECK (action ~ '^[a-z][a-z0-9_.]{2,63}$'),
    entity_type     text NOT NULL,
    entity_id       text,
    details         jsonb NOT NULL DEFAULT '{}',
    request_id      text,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_org_time ON audit_log (org_id, created_at);
CREATE TRIGGER audit_log_append_only BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION app_forbid_change();

-- updated_at bijhouden
CREATE TRIGGER organisations_touch BEFORE UPDATE ON organisations FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER locations_touch BEFORE UPDATE ON locations FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER users_touch BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER memberships_touch BEFORE UPDATE ON memberships FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER clients_touch BEFORE UPDATE ON clients FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER profiles_touch BEFORE UPDATE ON profiles FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER activity_templates_touch BEFORE UPDATE ON activity_templates FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER client_activities_touch BEFORE UPDATE ON client_activities FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER schedules_touch BEFORE UPDATE ON schedules FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER devices_touch BEFORE UPDATE ON devices FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();
CREATE TRIGGER org_ai_settings_touch BEFORE UPDATE ON org_ai_settings FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();

-- ---------------------------------------------------------------------------
-- Row-Level Security
-- ---------------------------------------------------------------------------

ALTER TABLE organisations ENABLE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON organisations
    USING (id = app_current_org()) WITH CHECK (id = app_current_org());

ALTER TABLE users ENABLE ROW LEVEL SECURITY;
-- Zichtbaar: jezelf en de leden van de huidige organisatie. Aanmaken mag (eerste keer inloggen).
CREATE POLICY users_select ON users FOR SELECT
    USING (id = app_current_user()
           OR EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = users.id AND m.org_id = app_current_org()));
CREATE POLICY users_insert ON users FOR INSERT WITH CHECK (true);
CREATE POLICY users_update ON users FOR UPDATE
    USING (id = app_current_user()
           OR (app_current_role() = 'admin'
               AND EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = users.id AND m.org_id = app_current_org())));

-- Standaardbeleid: alleen rijen van de huidige organisatie.
DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'locations', 'memberships', 'clients', 'profiles', 'activity_templates', 'template_versions',
        'client_activities', 'schedules', 'devices', 'pairing_codes', 'settings_packages', 'device_events',
        'conversation_summaries', 'device_commands', 'trend_digests', 'trend_questions', 'org_ai_settings',
        'ai_usage', 'audit_log'
    ] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY org_isolation ON %I USING (org_id = app_current_org()) '
                       'WITH CHECK (org_id = app_current_org())', t);
    END LOOP;
END
$$;

-- ---------------------------------------------------------------------------
-- Rechten van de app-rol
-- ---------------------------------------------------------------------------

GRANT SELECT, INSERT, UPDATE ON organisations TO slingbag_app;
GRANT SELECT, INSERT, UPDATE ON users TO slingbag_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON
    locations, memberships, clients, profiles, activity_templates, client_activities, schedules,
    devices, pairing_codes, device_commands, trend_digests, trend_questions, org_ai_settings
    TO slingbag_app;
-- Onveranderlijk of alleen toevoegen:
GRANT SELECT, INSERT ON template_versions, device_events, conversation_summaries, ai_usage, audit_log TO slingbag_app;
GRANT SELECT, INSERT, UPDATE ON settings_packages TO slingbag_app;
GRANT SELECT ON client_activity_status TO slingbag_app;
GRANT EXECUTE ON FUNCTION app_current_org(), app_current_user(), app_current_role() TO slingbag_app;

-- ---------------------------------------------------------------------------
-- Opzoeken vóórdat de organisatie bekend is (SECURITY DEFINER, minimaal resultaat)
-- ---------------------------------------------------------------------------

-- Inloggen: lidmaatschappen bij een OIDC-identiteit.
CREATE FUNCTION slingbag_find_memberships(p_issuer text, p_subject text)
    RETURNS TABLE (user_id uuid, org_id uuid, role text)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
        SELECT u.id, m.org_id, m.role
        FROM users u
        JOIN memberships m ON m.user_id = u.id
        JOIN organisations o ON o.id = m.org_id AND o.archived_at IS NULL
        WHERE u.oidc_issuer = p_issuer AND u.oidc_subject = p_subject
    $$;

-- Organisatie bij een slug (alleen het id), bijvoorbeeld voor de ontwikkel-login.
CREATE FUNCTION slingbag_org_id_by_slug(p_slug text) RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$ SELECT id FROM organisations WHERE slug = p_slug AND archived_at IS NULL $$;

-- Apparaat-authenticatie: organisatie, sleutel en status van een apparaat.
CREATE FUNCTION slingbag_device_lookup(p_device_id uuid)
    RETURNS TABLE (org_id uuid, client_id uuid, public_key bytea, revoked boolean)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$ SELECT org_id, client_id, public_key, revoked_at IS NOT NULL FROM devices WHERE id = p_device_id $$;

-- Koppelen: organisatie en cliënt bij een nog geldige, ongebruikte koppelcode.
CREATE FUNCTION slingbag_pairing_lookup(p_code_hash bytea)
    RETURNS TABLE (pairing_code_id uuid, org_id uuid, client_id uuid)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
        SELECT id, org_id, client_id FROM pairing_codes
        WHERE code_hash = p_code_hash AND used_at IS NULL AND expires_at > now()
    $$;

REVOKE ALL ON FUNCTION slingbag_find_memberships(text, text), slingbag_org_id_by_slug(text),
    slingbag_device_lookup(uuid), slingbag_pairing_lookup(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_find_memberships(text, text), slingbag_org_id_by_slug(text),
    slingbag_device_lookup(uuid), slingbag_pairing_lookup(bytea) TO slingbag_app;
