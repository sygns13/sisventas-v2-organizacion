-- Tasas de impuesto, módulos y preferencias (H-ORG-04 a H-ORG-06). Corren en
-- datos.InTenantTx (RLS filtra por tenant), después de bloquear la empresa.

-- name: Tasas :many
-- Todas las tasas del tenant: evento con el estado completo y validación de vigencias.
SELECT id, codigo_tributo, nombre, porcentaje, vigente_desde, vigente_hasta, predeterminada, version
  FROM tasas_impuesto
 ORDER BY codigo_tributo, nombre, vigente_desde, id;

-- name: TasaParaActualizar :one
SELECT id, codigo_tributo, nombre, porcentaje, vigente_desde, vigente_hasta, predeterminada, version
  FROM tasas_impuesto
 WHERE id = @id
   FOR UPDATE;

-- name: InsertarTasa :exec
INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde,
                            vigente_hasta, predeterminada, version, creado_por)
VALUES (@id, @tenant_id, @codigo_tributo, @nombre, @porcentaje, @vigente_desde,
        @vigente_hasta, @predeterminada, @version, @actor);

-- name: ActualizarTasa :execrows
UPDATE tasas_impuesto
   SET codigo_tributo = @codigo_tributo, nombre = @nombre, porcentaje = @porcentaje,
       vigente_desde = @vigente_desde, vigente_hasta = @vigente_hasta,
       predeterminada = @predeterminada, version = @version
 WHERE id = @id;

-- name: FijarVersionTasas :execrows
UPDATE empresas SET version_tasas = @version WHERE id = @id;

-- name: FijarVersionModulos :execrows
UPDATE empresas SET version_modulos = @version WHERE id = @id;

-- name: Modulos :many
SELECT modulo, habilitado FROM modulos_empresa;

-- name: GuardarModulo :exec
-- Upsert: orgctl siembra los cinco en el alta; si faltara alguno, se crea.
INSERT INTO modulos_empresa (tenant_id, modulo, habilitado, actualizado_por)
VALUES (@tenant_id, @modulo, @habilitado, @actor)
ON CONFLICT (tenant_id, modulo) DO UPDATE
   SET habilitado = EXCLUDED.habilitado, actualizado_en = now(),
       actualizado_por = EXCLUDED.actualizado_por;

-- name: Preferencias :many
-- Cero o una fila (orgctl la crea en el alta).
SELECT impresion_copias, impresion_vista_previa, impresion_formato, mfa_obligatorio_admins,
       moneda_predeterminada, version
  FROM preferencias_empresa
   FOR UPDATE;

-- name: GuardarPreferencias :exec
INSERT INTO preferencias_empresa (tenant_id, impresion_copias, impresion_vista_previa, impresion_formato,
                                  mfa_obligatorio_admins, moneda_predeterminada, version, actualizado_por)
VALUES (@tenant_id, @impresion_copias, @impresion_vista_previa, @impresion_formato,
        @mfa_obligatorio_admins, @moneda_predeterminada, @version, @actor)
ON CONFLICT (tenant_id) DO UPDATE
   SET impresion_copias = EXCLUDED.impresion_copias,
       impresion_vista_previa = EXCLUDED.impresion_vista_previa,
       impresion_formato = EXCLUDED.impresion_formato,
       mfa_obligatorio_admins = EXCLUDED.mfa_obligatorio_admins,
       moneda_predeterminada = EXCLUDED.moneda_predeterminada,
       version = EXCLUDED.version, actualizado_en = now(),
       actualizado_por = EXCLUDED.actualizado_por;

-- name: AdministradoresEmpresa :many
-- Owner/admin de la empresa que existen en el IdP (PENDIENTE_IDP y FALLIDO no llegaron
-- a crearse o se compensaron, design §6.2). La lista sale de la BD: las búsquedas del
-- IdP con FGAP devuelven vacío (R48).
SELECT id
  FROM usuarios_empresa
 WHERE roles && ARRAY['empresa-owner', 'empresa-admin']::text[]
   AND estado IN ('INVITADO', 'ACTIVO', 'INACTIVO')
 ORDER BY id;

-- name: MfaRequerido :one
-- R54: owner/admin en alguna empresa con MFA obligatorio (función SECURITY DEFINER, 00003).
SELECT mfa_requerido(@usuario_id::text)::boolean AS requerido;
