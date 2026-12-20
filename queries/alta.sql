-- Alta de empresa (orgctl empresa crear; H-ORG-02, design §6.1). Corre con el
-- rol organizacion_plataforma (BYPASSRLS): toda consulta filtra por RUC o id
-- explícitos, nunca depende de RLS.

-- name: AvanceAlta :many
SELECT ruc, paso, estado, detalle
  FROM altas_empresa
 WHERE ruc = @ruc;

-- name: GuardarAvanceAlta :exec
INSERT INTO altas_empresa (ruc, paso, estado, detalle)
VALUES (@ruc, @paso, @estado, @detalle)
ON CONFLICT (ruc) DO UPDATE
   SET paso = EXCLUDED.paso, estado = EXCLUDED.estado, detalle = EXCLUDED.detalle, actualizado_en = now();

-- name: EmpresaPorRUC :many
SELECT id FROM empresas WHERE ruc = @ruc;

-- name: EmpresaAlta :one
SELECT id, ruc, razon_social, nombre_comercial, direccion_fiscal, ubigeo, telefono,
       email, estado, version, version_tasas, version_modulos
  FROM empresas
 WHERE id = @id;

-- name: InsertarEmpresa :exec
INSERT INTO empresas (id, ruc, razon_social, nombre_comercial, direccion_fiscal, ubigeo, telefono, email,
                      estado, version, version_tasas, version_modulos, creado_por, actualizado_por)
VALUES (@id, @ruc, @razon_social, @nombre_comercial, @direccion_fiscal, @ubigeo, @telefono, @email,
        @estado, @version, @version_tasas, @version_modulos, @actor, @actor);

-- name: FijarOrganizacionEmpresa :execrows
UPDATE empresas SET kc_org_id = @kc_org_id WHERE id = @id;
