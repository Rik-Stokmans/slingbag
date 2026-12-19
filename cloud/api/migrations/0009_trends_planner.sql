-- 0009_trends_planner.sql: organisaties opzoeken voor de planner van de weekoverzichten.
--
-- De planner in internal/trends draait zonder ingelogde medewerker. Onder RLS ziet de app-rol
-- zonder app.org_id niets, ook niet welke organisaties er zijn. Deze functie geeft alleen de
-- id's van actieve organisaties; daarna werkt de planner per organisatie gewoon via WithOrgTx.

CREATE FUNCTION slingbag_active_org_ids()
    RETURNS SETOF uuid
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
    AS $$ SELECT id FROM organisations WHERE archived_at IS NULL ORDER BY id $$;

REVOKE ALL ON FUNCTION slingbag_active_org_ids() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION slingbag_active_org_ids() TO slingbag_app;
