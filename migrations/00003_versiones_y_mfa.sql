-- Versión por tenant de tasas y módulos (P-ORG-11, R191) y cálculo de mfa_requerido
-- entre empresas (03-organizacion T5, H-ORG-06; R48, R54).

-- +goose Up

-- aggregateversion de TasasImpuestoActualizadas y ModulosEmpresaActualizados; ETag de
-- PUT /modulos. Se incrementan en la misma transacción que el outbox (bajo el bloqueo
-- de la fila de la empresa).
ALTER TABLE empresas
  ADD COLUMN version_tasas   integer NOT NULL DEFAULT 1,
  ADD COLUMN version_modulos integer NOT NULL DEFAULT 1;

-- mfa_requerido(usuario): true si el usuario es empresa-owner o empresa-admin en alguna
-- empresa con seguridad.mfaObligatorioAdmins (R54). Lee usuarios de otros tenants, que
-- RLS oculta a organizacion_app: corre como el owner (SECURITY DEFINER) y devuelve solo
-- un booleano (decisión de T5). RLS está forzada también para el owner; las políticas
-- de abajo le dejan leer esas dos tablas (como dueño ya podía desactivar RLS: no gana
-- privilegios). Incluye todos los estados del usuario: más MFA es lo seguro.
-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('CREATE POLICY lectura_owner ON usuarios_empresa FOR SELECT TO %I USING (true)', current_user);
  EXECUTE format('CREATE POLICY lectura_owner ON preferencias_empresa FOR SELECT TO %I USING (true)', current_user);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION mfa_requerido(usuario text) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT EXISTS (
    SELECT 1
      FROM public.usuarios_empresa u
      JOIN public.preferencias_empresa p ON p.tenant_id = u.tenant_id
     WHERE u.id = usuario
       AND u.roles && ARRAY['empresa-owner', 'empresa-admin']::text[]
       AND p.mfa_obligatorio_admins)
$fn$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION mfa_requerido(text) FROM PUBLIC;

-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('GRANT EXECUTE ON FUNCTION mfa_requerido(text) TO %I', current_database() || '_app');
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION mfa_requerido(text);
DROP POLICY lectura_owner ON preferencias_empresa;
DROP POLICY lectura_owner ON usuarios_empresa;
ALTER TABLE empresas DROP COLUMN version_modulos, DROP COLUMN version_tasas;
