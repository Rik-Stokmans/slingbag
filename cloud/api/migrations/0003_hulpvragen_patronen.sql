-- 0003_hulpvragen_patronen.sql: hulpvragen van de slingbag, patronen per cliënt en suggesties.
--
-- Alleen toevoegingen. (Het nummer 0003 komt na 0002 en vóór 0009/0020; de migratieloper voert
-- elk ontbrekend nummer uit, ook op een database waar 0009 en later al gedraaid hebben. Deze
-- migratie gebruikt daarom alleen tabellen en functies uit 0001 en 0002.)
--
-- * help_requests: één rij per gebeurtenis hulpvraag (docs/protocol.md 6.5). Categorie, korte
--   reden zonder namen, spoed, uitkomst en tijdstip; nooit gesprekstekst.
-- * pattern_settings: drempels voor patronen per organisatie (standaard 3 keer in 14 dagen).
-- * client_patterns: terugkerende onderwerpen per cliënt, berekend in internal/trends uit de
--   gesprekssamenvattingen en hulpvragen (vaste regels, geen AI).
-- * pattern_suggestions: 1 tot 3 praktische suggesties per patroon voor de begeleider, met de
--   reactie van een medewerker (gedaan of niet nuttig) en de datum van "gedaan".
-- * ai_usage.purpose krijgt de waarde trends_suggestie (kosten van het maken van suggesties).

-- ---------------------------------------------------------------------------
-- Hulpvragen
-- ---------------------------------------------------------------------------

CREATE TABLE help_requests (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id       uuid NOT NULL,
    device_id    uuid NOT NULL,
    client_id    uuid,
    seq          bigint NOT NULL,
    requested_at timestamptz NOT NULL,
    category     text NOT NULL CHECK (category IN ('activiteit', 'orientatie', 'herinnering', 'gezelschap',
                                                    'praktisch', 'gezondheid', 'onrust', 'begeleider',
                                                    'technisch', 'overig')),
    reason       text NOT NULL CHECK (length(reason) BETWEEN 1 AND 200),
    urgent       boolean NOT NULL DEFAULT false,
    outcome      text CHECK (outcome IN ('begeleider_gemeld', 'bericht_klaargezet')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, seq),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE
);

CREATE INDEX help_requests_client ON help_requests (org_id, client_id, requested_at);

-- ---------------------------------------------------------------------------
-- Drempels per organisatie
-- ---------------------------------------------------------------------------

CREATE TABLE pattern_settings (
    org_id      uuid PRIMARY KEY REFERENCES organisations (id) ON DELETE CASCADE,
    min_count   integer NOT NULL DEFAULT 3 CHECK (min_count BETWEEN 2 AND 20),
    window_days integer NOT NULL DEFAULT 14 CHECK (window_days BETWEEN 7 AND 90),
    updated_by  uuid REFERENCES users (id),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Patronen
-- ---------------------------------------------------------------------------

-- Een terugkerend onderwerp bij één cliënt. keywords zijn de genormaliseerde kernwoorden
-- (stammen), keyword_labels de leesbare vorm. examples zijn hooguit drie korte, opgeschoonde
-- samenvattingen of redenen. occurrences telt binnen het venster (window_days) tot de laatste
-- analyse; recent_count en previous_count zijn de tweede en de eerste helft van dat venster.
CREATE TABLE client_patterns (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id           uuid NOT NULL,
    client_id        uuid NOT NULL,
    category         text NOT NULL CHECK (category IN ('activiteit', 'orientatie', 'herinnering', 'gezelschap',
                                                        'praktisch', 'gezondheid', 'onrust', 'begeleider',
                                                        'technisch', 'overig')),
    keywords         text[] NOT NULL CHECK (cardinality(keywords) BETWEEN 1 AND 5),
    keyword_labels   text[] NOT NULL CHECK (cardinality(keyword_labels) BETWEEN 1 AND 5),
    occurrences      integer NOT NULL CHECK (occurrences >= 0),
    recent_count     integer NOT NULL DEFAULT 0 CHECK (recent_count >= 0),
    previous_count   integer NOT NULL DEFAULT 0 CHECK (previous_count >= 0),
    trend            text NOT NULL DEFAULT 'gelijk' CHECK (trend IN ('stijgend', 'dalend', 'gelijk')),
    status           text NOT NULL DEFAULT 'actief' CHECK (status IN ('actief', 'afgenomen')),
    first_seen_at    timestamptz NOT NULL,
    last_seen_at     timestamptz NOT NULL,
    examples         jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(examples) = 'array'),
    sources          jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(sources) = 'object'),
    window_days      integer NOT NULL CHECK (window_days BETWEEN 7 AND 90),
    min_count        integer NOT NULL CHECK (min_count BETWEEN 2 AND 20),
    -- nieuw = suggesties nog maken, bezig, klaar, of budget_bereikt (later opnieuw proberen)
    suggestion_state text NOT NULL DEFAULT 'nieuw'
                     CHECK (suggestion_state IN ('nieuw', 'bezig', 'klaar', 'budget_bereikt')),
    suggestion_claimed_at timestamptz,
    detected_at      timestamptz NOT NULL DEFAULT now(),
    analysed_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (last_seen_at >= first_seen_at),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);

CREATE INDEX client_patterns_client ON client_patterns (org_id, client_id, category);

-- Suggesties: signalen voor de begeleider, nooit een diagnose of medisch advies.
CREATE TABLE pattern_suggestions (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id     uuid NOT NULL,
    pattern_id uuid NOT NULL,
    client_id  uuid NOT NULL,
    position   smallint NOT NULL CHECK (position BETWEEN 1 AND 3),
    kind       text NOT NULL CHECK (kind IN ('label_foto', 'vaste_plek', 'herinnering', 'activiteit', 'zorgteam', 'overig')),
    text       text NOT NULL CHECK (length(text) BETWEEN 1 AND 300),
    source     text NOT NULL CHECK (source IN ('ai', 'regel')),
    model      text,
    status     text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'gedaan', 'niet_nuttig')),
    note       text CHECK (length(note) <= 500),
    done_at    timestamptz,
    acted_by   uuid REFERENCES users (id),
    acted_at   timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'gedaan') = (done_at IS NOT NULL)),
    UNIQUE (pattern_id, position),
    FOREIGN KEY (org_id, pattern_id) REFERENCES client_patterns (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);

CREATE INDEX pattern_suggestions_client ON pattern_suggestions (org_id, client_id, status);

CREATE TRIGGER pattern_settings_touch BEFORE UPDATE ON pattern_settings
    FOR EACH ROW EXECUTE FUNCTION app_touch_updated_at();

-- ---------------------------------------------------------------------------
-- Row-Level Security en rechten
-- ---------------------------------------------------------------------------

DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['help_requests', 'pattern_settings', 'client_patterns', 'pattern_suggestions'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY org_isolation ON %I USING (org_id = app_current_org()) '
                       'WITH CHECK (org_id = app_current_org())', t);
    END LOOP;
END
$$;

-- Hulpvragen zijn net als gesprekssamenvattingen alleen toevoegen.
GRANT SELECT, INSERT ON help_requests TO slingbag_app;
GRANT SELECT, INSERT, UPDATE ON pattern_settings, client_patterns, pattern_suggestions TO slingbag_app;

-- ---------------------------------------------------------------------------
-- Kosten van suggesties
-- ---------------------------------------------------------------------------

ALTER TABLE ai_usage DROP CONSTRAINT IF EXISTS ai_usage_purpose_check;
ALTER TABLE ai_usage ADD CONSTRAINT ai_usage_purpose_check
    CHECK (purpose IN ('gesprek', 'transcriptie', 'spraak', 'geheugen', 'vulzin',
                       'trends_overzicht', 'trends_vraag', 'trends_suggestie'));
