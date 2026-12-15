-- Catálogos globales (sin RLS; la app solo lee). Los usan el subgrafo (T8) y las validaciones de T4–T6.

-- name: ListarDepartamentos :many
SELECT codigo, nombre FROM departamentos ORDER BY codigo;

-- name: ListarProvincias :many
SELECT codigo, departamento, nombre FROM provincias WHERE departamento = $1 ORDER BY codigo;

-- name: ListarDistritos :many
SELECT ubigeo, provincia, nombre FROM distritos WHERE provincia = $1 ORDER BY ubigeo;

-- name: ExisteDistrito :one
SELECT EXISTS (SELECT 1 FROM distritos WHERE ubigeo = $1);

-- name: ListarTiposDocumentoIdentidad :many
SELECT codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad WHERE activo ORDER BY codigo;
