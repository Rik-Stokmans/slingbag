-- 0002_beveiliging_transcripten.sql: aanvullingen na de beveiligingsreview.
--
-- Alleen toevoegingen: bestaande tabellen krijgen kolommen, er komen functies en één tabel bij.
-- (Het nummer 0002 komt na 0001 en vóór 0009/0020; de migratieloper voert elk ontbrekend
-- nummer uit, ook op een database waar 0009 en 0020 al gedraaid hebben.)
--
-- * Koppelcodes: een teller met mislukte pogingen per code in de database, zodat de grens over
--   alle API-instanties heen geldt. Na 5 mislukte pogingen is de code verbrand.
-- * Apparaten: tijdstip van het laatst ondertekende statusrapport (tegen het opnieuw afspelen van
--   een oude status via de telefoon).
-- * AI-instellingen: zdr_only mag uit (alleen door een admin, met een auditregel in de API).
-- * Opt-in transcripties per cliënt: vlag transcripten_delen (standaard uit), bewaartermijn per
--   organisatie (standaard 30, hooguit 90 dagen) en de tabel conversation_transcripts.

-- ---------------------------------------------------------------------------
-- Koppelcodes: mislukte pogingen en verbranden
-- ---------------------------------------------------------------------------

ALTER TABLE pairing_codes
    ADD COLUMN failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    ADD COLUMN burned_at       timestamptz;

-- Koppelen: de code bij een hash, ook als hij al gebruikt is (voor een herhaald verzoek van
-- hetzelfde apparaat). Verlopen en verbrande codes zijn niet op te zoeken.
CREATE FUNCTION slingbag_pairing_lookup_v2(p_code_hash bytea)
    RETURNS TABLE (pairing_code_id uuid, org_id uuid, client_id uuid, used boolean, device_id uuid)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
        SELECT id, org_id, client_id, used_at IS NOT NULL, device_id FROM pairing_codes
        WHERE code_hash = p_code_hash AND expires_at > now() AND burned_at IS NULL
    $$;

-- Telt een mislukte poging voor een code en verbrandt hem bij de vijfde. Geeft het nieuwe aantal.
CREATE FUNCTION slingbag_pairing_failed(p_code_id uuid) RETURNS integer
    LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
        UPDATE pairing_codes
        SET failed_attempts = failed_attempts + 1,
            burned_at = CASE WHEN failed_attempts + 1 >= 5 THEN coalesce(burned_at, now()) ELSE burned_at END
        WHERE id = p_code_id
        RETURNING failed_attempts
    $$;

REVOKE ALL ON FUNCTION slingbag_pairing_lookup_v2(bytea), slingbag_pairing_failed(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_pairing_lookup_v2(bytea), slingbag_pairing_failed(uuid) TO slingbag_app;

-- ---------------------------------------------------------------------------
-- Apparaten: laatste ondertekende status
-- ---------------------------------------------------------------------------

ALTER TABLE devices ADD COLUMN last_status_report_at timestamptz;

-- ---------------------------------------------------------------------------
-- AI-instellingen: zdr_only instelbaar
-- ---------------------------------------------------------------------------

ALTER TABLE org_ai_settings DROP CONSTRAINT IF EXISTS org_ai_settings_zdr_only_check;

-- ---------------------------------------------------------------------------
-- Opt-in transcripties
-- ---------------------------------------------------------------------------

ALTER TABLE clients ADD COLUMN transcripten_delen boolean NOT NULL DEFAULT false;

ALTER TABLE organisations
    ADD COLUMN transcript_bewaartermijn_dagen integer NOT NULL DEFAULT 30
        CHECK (transcript_bewaartermijn_dagen BETWEEN 1 AND 90);

-- Eén transcriptie per hulpknopgesprek, alleen als transcripten_delen bij de cliënt aan stond
-- toen hij binnenkwam. Alleen admin en begeleider lezen hem (elke keer met een auditregel);
-- de trendomgeving en AI-prompts gebruiken deze tabel nooit.
CREATE TABLE conversation_transcripts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id          uuid NOT NULL REFERENCES organisations (id) ON DELETE CASCADE,
    device_id       uuid NOT NULL,
    client_id       uuid NOT NULL,
    conversation_id text NOT NULL CHECK (conversation_id ~ '^[A-Za-z0-9_-]{1,64}$'),
    summary_seq     bigint CHECK (summary_seq >= 1),
    started_at      timestamptz NOT NULL,
    turns           jsonb NOT NULL CHECK (jsonb_typeof(turns) = 'array' AND jsonb_array_length(turns) BETWEEN 1 AND 200),
    received_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, conversation_id),
    UNIQUE (org_id, id),
    FOREIGN KEY (org_id, device_id) REFERENCES devices (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE CASCADE
);
CREATE INDEX conversation_transcripts_client ON conversation_transcripts (org_id, client_id, started_at);
CREATE INDEX conversation_transcripts_received ON conversation_transcripts (received_at);

-- Strenger dan het standaardbeleid: naast de organisatie moet de transactie expliciet
-- app.transcripts = '1' zetten (alleen de transcriptieroutes doen dat) en moet de rol admin,
-- begeleider of apparaat zijn. Code die dat niet doet (zoals de trendomgeving) ziet niets.
ALTER TABLE conversation_transcripts ENABLE ROW LEVEL SECURITY;
CREATE POLICY transcript_access ON conversation_transcripts
    USING (org_id = app_current_org()
           AND current_setting('app.transcripts', true) = '1'
           AND app_current_role() IN ('admin', 'begeleider', 'apparaat'))
    WITH CHECK (org_id = app_current_org()
                AND current_setting('app.transcripts', true) = '1'
                AND app_current_role() IN ('admin', 'begeleider', 'apparaat'));

GRANT SELECT, INSERT ON conversation_transcripts TO slingbag_app;

-- Bewaartermijn: verwijdert transcripties die ouder zijn dan de termijn van hun organisatie.
-- Draait zonder organisatiescope (planner in de API); geeft het aantal verwijderde rijen.
CREATE FUNCTION slingbag_purge_transcripts() RETURNS integer
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
    DECLARE
        v_count integer;
    BEGIN
        DELETE FROM conversation_transcripts t
        USING organisations o
        WHERE o.id = t.org_id
          AND t.received_at < now() - make_interval(days => o.transcript_bewaartermijn_dagen);
        GET DIAGNOSTICS v_count = ROW_COUNT;
        RETURN v_count;
    END
    $$;

REVOKE ALL ON FUNCTION slingbag_purge_transcripts() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_purge_transcripts() TO slingbag_app;
