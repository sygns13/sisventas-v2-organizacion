-- Lista de tenants para el reconciliador con el IdP y SolicitarSnapshots "todos" (03-organizacion T7,
-- design §6.4 y §3.2). RLS deja ver a organizacion_app solo la empresa del tenant fijado: como
-- mfa_requerido (R201), empresas_ids() corre como el owner (SECURITY DEFINER) y devuelve solo los ids
-- (incluye las SUSPENDIDA: también tienen réplicas). EXECUTE solo para _app.

-- +goose Up

-- RLS está forzada también para el owner (00001): esta política le deja leer empresas (como dueño ya
-- podía desactivar RLS: no gana privilegios).
-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('CREATE POLICY lectura_owner ON empresas FOR SELECT TO %I USING (true)', current_user);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION empresas_ids() RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT id FROM public.empresas ORDER BY id
$fn$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION empresas_ids() FROM PUBLIC;

-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('GRANT EXECUTE ON FUNCTION empresas_ids() TO %I', current_database() || '_app');
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION empresas_ids();
DROP POLICY lectura_owner ON empresas;
