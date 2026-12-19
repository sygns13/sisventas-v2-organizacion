-- Lecturas del subgrafo GraphQL (design §3.3, T8). Las del tenant corren en datos.InTenantTx de solo
-- lectura (RLS filtra por tenant); las de catálogos, sobre el pool (sin RLS). Sin FOR UPDATE.
-- Las *PorIDs/*PorCodigos son los lotes de los DataLoader (sin N+1, GQL-R2).

-- name: EmpresasPorIDs :many
SELECT id, ruc, razon_social, nombre_comercial, direccion_fiscal, ubigeo, telefono, email,
       version, version_modulos
  FROM empresas
 WHERE id = ANY(@ids::uuid[]);

-- name: EstablecimientosFiltrados :many
SELECT id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo,
       hereda_domicilio_fiscal, activo, version
  FROM establecimientos
 WHERE sqlc.narg(activos)::boolean IS NULL OR activo = sqlc.narg(activos)::boolean
 ORDER BY codigo_sunat, id;

-- name: EstablecimientosPorIDs :many
SELECT id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo,
       hereda_domicilio_fiscal, activo, version
  FROM establecimientos
 WHERE id = ANY(@ids::uuid[]);

-- name: EstablecimientosDeUsuarios :many
-- Asignados a cada usuario (los de "todos" no tienen filas en usuario_establecimientos).
SELECT ue.usuario_id, e.id, e.nombre, e.codigo, e.codigo_sunat, e.es_punto_venta, e.es_almacen, e.direccion,
       e.ubigeo, e.hereda_domicilio_fiscal, e.activo, e.version
  FROM usuario_establecimientos ue
  JOIN establecimientos e ON e.tenant_id = ue.tenant_id AND e.id = ue.establecimiento_id
 WHERE ue.usuario_id = ANY(@usuarios::text[])
 ORDER BY ue.usuario_id, e.codigo_sunat, e.id;

-- name: MisEstablecimientos :many
-- Activos asignados al usuario del token (L5, IDN-R6): todos si todos_establecimientos. Vacío si el
-- usuario no es de la empresa o no está INVITADO/ACTIVO.
SELECT e.id, e.nombre, e.codigo, e.codigo_sunat, e.es_punto_venta, e.es_almacen, e.direccion, e.ubigeo,
       e.hereda_domicilio_fiscal, e.activo, e.version
  FROM establecimientos e
  JOIN usuarios_empresa u ON u.tenant_id = e.tenant_id AND u.id = @usuario_id::text
 WHERE e.activo
   AND u.estado IN ('INVITADO', 'ACTIVO')
   AND (u.todos_establecimientos OR EXISTS (
         SELECT 1 FROM usuario_establecimientos ue
          WHERE ue.tenant_id = e.tenant_id AND ue.usuario_id = u.id AND ue.establecimiento_id = e.id))
 ORDER BY e.codigo_sunat, e.id;

-- name: ModulosLectura :many
SELECT modulo, habilitado FROM modulos_empresa;

-- name: VersionModulos :one
-- Contador por tenant de PUT /modulos (R191).
SELECT version_modulos FROM empresas WHERE id = current_setting('app.tenant_id')::uuid;

-- name: PreferenciasLectura :many
-- Cero o una fila (orgctl la crea en el alta).
SELECT impresion_copias, impresion_vista_previa, impresion_formato, mfa_obligatorio_admins,
       moneda_predeterminada, version
  FROM preferencias_empresa;

-- name: UsuariosPagina :many
-- H-ORG-07 (L11): búsqueda por nombre, email o número de documento; todos los estados (decisión de T8).
-- @buscar es un patrón ILIKE ya escapado ('%' = sin filtro).
SELECT id, email::text AS email, nombres, apellidos, tipo_documento, numero_documento, telefono, roles,
       todos_establecimientos, estado, version
  FROM usuarios_empresa
 WHERE (nombres || ' ' || apellidos) ILIKE @buscar::text
    OR (apellidos || ' ' || nombres) ILIKE @buscar::text
    OR email::text ILIKE @buscar::text
    OR numero_documento ILIKE @buscar::text
 ORDER BY apellidos, nombres, id
 LIMIT @limite::integer OFFSET @desde::integer;

-- name: ContarUsuarios :one
SELECT count(*)::integer
  FROM usuarios_empresa
 WHERE (nombres || ' ' || apellidos) ILIKE @buscar::text
    OR (apellidos || ' ' || nombres) ILIKE @buscar::text
    OR email::text ILIKE @buscar::text
    OR numero_documento ILIKE @buscar::text;

-- name: UsuariosPorIDs :many
SELECT id, email::text AS email, nombres, apellidos, tipo_documento, numero_documento, telefono, roles,
       todos_establecimientos, estado, version
  FROM usuarios_empresa
 WHERE id = ANY(@ids::text[]);

-- name: DistritosPorUbigeos :many
-- Distrito con su provincia y departamento en una consulta (DataLoader de ubigeo).
SELECT d.ubigeo, d.nombre, p.codigo AS provincia, p.nombre AS provincia_nombre,
       dp.codigo AS departamento, dp.nombre AS departamento_nombre
  FROM distritos d
  JOIN provincias p ON p.codigo = d.provincia
  JOIN departamentos dp ON dp.codigo = p.departamento
 WHERE d.ubigeo::text = ANY(@ubigeos::text[]);

-- name: DistritosDeProvincia :many
SELECT d.ubigeo, d.nombre, p.codigo AS provincia, p.nombre AS provincia_nombre,
       dp.codigo AS departamento, dp.nombre AS departamento_nombre
  FROM distritos d
  JOIN provincias p ON p.codigo = d.provincia
  JOIN departamentos dp ON dp.codigo = p.departamento
 WHERE d.provincia = @provincia
 ORDER BY d.ubigeo;

-- name: ProvinciasDeDepartamento :many
SELECT p.codigo, p.nombre, dp.codigo AS departamento, dp.nombre AS departamento_nombre
  FROM provincias p
  JOIN departamentos dp ON dp.codigo = p.departamento
 WHERE p.departamento = @departamento
 ORDER BY p.codigo;

-- name: TiposDocumentoPorCodigos :many
-- Incluye los inactivos: un usuario puede tener un tipo que ya no se ofrece.
SELECT codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad
 WHERE codigo = ANY(@codigos::text[]);
