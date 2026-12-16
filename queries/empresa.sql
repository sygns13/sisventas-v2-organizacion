-- Empresa del tenant (H-ORG-01). RLS deja ver solo la fila del tenant; el id
-- se pasa igual (defensa en profundidad).

-- name: EmpresaParaActualizar :one
-- Bloquea la fila: serializa los comandos de configuración del tenant
-- (último punto de venta, ORG-R5; unicidades; versión).
SELECT id, ruc, razon_social, nombre_comercial, direccion_fiscal, ubigeo, telefono,
       email, estado, version, version_tasas, version_modulos
  FROM empresas
 WHERE id = @id
   FOR UPDATE;

-- name: ActualizarEmpresa :execrows
UPDATE empresas
   SET razon_social = @razon_social, nombre_comercial = @nombre_comercial,
       direccion_fiscal = @direccion_fiscal, ubigeo = @ubigeo, telefono = @telefono,
       email = @email, version = @version, actualizado_en = now(),
       actualizado_por = @actualizado_por
 WHERE id = @id;

-- name: InsertarAuditoria :exec
-- ORG-R8: quién, cuándo, antes y después. La app solo inserta.
INSERT INTO auditoria_configuracion (id, tenant_id, actor, accion, entidad, entidad_id, antes, despues, trace_id)
VALUES (@id, @tenant_id, @actor, @accion, @entidad, @entidad_id, @antes, @despues, @trace_id);
