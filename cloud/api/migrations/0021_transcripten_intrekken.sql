-- 0021_transcripten_intrekken.sql: transcripties verwijderen als een admin het delen uitzet.
--
-- Zet een admin transcripten_delen voor een cliënt uit, dan verdwijnen ook de transcripties die al
-- in de cloud staan (internal/clients, setTranscripts; met een eigen auditregel). De app-rol heeft
-- zelf geen DELETE-recht op conversation_transcripts; deze functie mag alleen binnen de eigen
-- organisatie en alleen met de rol admin verwijderen.

CREATE FUNCTION slingbag_delete_client_transcripts(p_client uuid) RETURNS integer
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$
    DECLARE
        v_count integer;
    BEGIN
        IF app_current_org() IS NULL OR app_current_role() IS DISTINCT FROM 'admin' THEN
            RAISE EXCEPTION 'alleen een admin van de organisatie mag transcripties verwijderen'
                USING ERRCODE = '42501';
        END IF;
        DELETE FROM conversation_transcripts
        WHERE org_id = app_current_org() AND client_id = p_client;
        GET DIAGNOSTICS v_count = ROW_COUNT;
        RETURN v_count;
    END
    $$;

REVOKE ALL ON FUNCTION slingbag_delete_client_transcripts(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_delete_client_transcripts(uuid) TO slingbag_app;
