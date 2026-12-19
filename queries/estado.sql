-- Estado completo del tenant (gRPC ObtenerEstadoTenant y OrganizacionSnapshot, design §3.2 y §5) y
-- reconciliación con el IdP (design §6.4). Corren en datos.InTenantTx (RLS filtra por tenant), salvo
-- EmpresasIDs.

-- name: EmpresasIDs :many
-- Todos los tenants (función SECURITY DEFINER, 00005): reconciliador y SolicitarSnapshots "todos".
SELECT empresas_ids()::uuid AS id;

-- name: Establecimientos :many
SELECT id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo,
       hereda_domicilio_fiscal, activo, version
  FROM establecimientos
 ORDER BY codigo_sunat, id;

-- name: UsuariosEmpresa :many
-- Usuarios que existen en el IdP (sin PENDIENTE_IDP ni FALLIDO: nunca se publicaron, design §6.2), con
-- sus establecimientos asignados.
SELECT u.id, u.nombres, u.apellidos, u.roles, u.todos_establecimientos, u.estado, u.version,
       COALESCE(array_agg(ue.establecimiento_id ORDER BY ue.establecimiento_id)
                  FILTER (WHERE ue.establecimiento_id IS NOT NULL), '{}')::uuid[] AS establecimiento_ids
  FROM usuarios_empresa u
  LEFT JOIN usuario_establecimientos ue ON ue.tenant_id = u.tenant_id AND ue.usuario_id = u.id
 WHERE u.estado IN ('INVITADO', 'ACTIVO', 'INACTIVO')
 GROUP BY u.tenant_id, u.id
 ORDER BY u.id;

-- name: UsuariosConciliables :many
-- Lo que el reconciliador compara con el IdP (sin los FALLIDO, que no existen allí).
SELECT id, email::text AS email, roles, estado, version, actualizado_en
  FROM usuarios_empresa
 WHERE estado <> 'FALLIDO'
 ORDER BY id;
