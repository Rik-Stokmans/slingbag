-- 0020_org_sjablonen_clienten.sql: aanvullingen voor internal/org, internal/templates en internal/clients.
--
-- * Uitnodigingen voor medewerkers: een uitgenodigde medewerker is een rij in users met
--   oidc_issuer = 'uitnodiging' (en een willekeurig subject) plus een gewoon lidmaatschap.
--   Bij de eerste login met een geverifieerd e-mailadres koppelt slingbag_claim_invitations
--   die uitnodiging aan de echte OIDC-identiteit.
-- * Concepten van sjablonen: één concept per sjabloon, opgeslagen bij het sjabloon zelf.
--   Publiceren maakt er een nieuwe, onveranderlijke rij in template_versions van.
-- * Spreekpauze per gebruikersprofiel (leeg = de waarde van de cliënt in help_settings).
--
-- Het nummer 0020 is gekozen om botsingen met migraties van andere domeinen te voorkomen.

-- ---------------------------------------------------------------------------
-- Concepten van sjablonen
-- ---------------------------------------------------------------------------

ALTER TABLE activity_templates
    ADD COLUMN draft_content      jsonb,
    ADD COLUMN draft_change_note  text NOT NULL DEFAULT '' CHECK (length(draft_change_note) <= 500),
    ADD COLUMN draft_base_version integer,
    ADD COLUMN draft_updated_by   uuid REFERENCES users (id),
    ADD COLUMN draft_updated_at   timestamptz,
    ADD CONSTRAINT activity_templates_draft_shape CHECK (
        draft_content IS NULL
        OR (jsonb_typeof(draft_content) = 'object'
            AND jsonb_typeof(draft_content -> 'stappen') = 'array'
            AND jsonb_array_length(draft_content -> 'stappen') >= 1));

-- ---------------------------------------------------------------------------
-- Spreekpauze per profiel
-- ---------------------------------------------------------------------------

ALTER TABLE profiles
    ADD COLUMN speech_pause_s numeric(2, 1) CHECK (speech_pause_s BETWEEN 0.6 AND 5);

-- ---------------------------------------------------------------------------
-- Uitnodigingen voor medewerkers
-- ---------------------------------------------------------------------------

CREATE INDEX users_invitation_email ON users (lower(email)) WHERE oidc_issuer = 'uitnodiging';

-- Koppelt openstaande uitnodigingen voor p_email aan de OIDC-identiteit (p_issuer, p_subject).
-- Bestaat die identiteit nog niet, dan wordt de eerste uitnodiging de echte medewerker; anders
-- verhuizen de lidmaatschappen naar de bestaande medewerker en verdwijnt de uitnodiging.
-- Geeft het aantal gekoppelde lidmaatschappen terug en schrijft per organisatie een auditregel.
-- Alleen aanroepen met een e-mailadres dat de OIDC-aanbieder heeft geverifieerd.
CREATE FUNCTION slingbag_claim_invitations(p_issuer text, p_subject text, p_email text) RETURNS integer
    LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
    DECLARE
        v_user  uuid;
        v_inv   record;
        v_org   uuid;
        v_count integer := 0;
    BEGIN
        IF coalesce(p_email, '') = '' OR coalesce(p_issuer, '') = '' OR coalesce(p_subject, '') = ''
           OR p_issuer = 'uitnodiging' THEN
            RETURN 0;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM users WHERE oidc_issuer = 'uitnodiging' AND lower(email) = lower(p_email)) THEN
            RETURN 0;
        END IF;
        SELECT id INTO v_user FROM users WHERE oidc_issuer = p_issuer AND oidc_subject = p_subject;
        FOR v_inv IN
            SELECT id FROM users
            WHERE oidc_issuer = 'uitnodiging' AND lower(email) = lower(p_email)
            ORDER BY created_at, id
            FOR UPDATE
        LOOP
            IF v_user IS NULL THEN
                UPDATE users SET oidc_issuer = p_issuer, oidc_subject = p_subject WHERE id = v_inv.id;
                v_user := v_inv.id;
                FOR v_org IN SELECT org_id FROM memberships WHERE user_id = v_user LOOP
                    INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id)
                    VALUES (v_org, v_user, 'staff.invitation_accepted', 'user', v_user::text);
                    v_count := v_count + 1;
                END LOOP;
            ELSE
                FOR v_org IN
                    UPDATE memberships m SET user_id = v_user
                    WHERE m.user_id = v_inv.id
                      AND NOT EXISTS (SELECT 1 FROM memberships x WHERE x.user_id = v_user AND x.org_id = m.org_id)
                    RETURNING m.org_id
                LOOP
                    INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id, details)
                    VALUES (v_org, v_user, 'staff.invitation_accepted', 'user', v_user::text,
                            jsonb_build_object('uitnodiging', v_inv.id::text));
                    v_count := v_count + 1;
                END LOOP;
                DELETE FROM memberships WHERE user_id = v_inv.id;
                DELETE FROM users WHERE id = v_inv.id;
            END IF;
        END LOOP;
        RETURN v_count;
    END
    $$;

REVOKE ALL ON FUNCTION slingbag_claim_invitations(text, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_claim_invitations(text, text, text) TO slingbag_app;
