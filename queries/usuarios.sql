-- Usuarios de la empresa (H-ORG-07, H-ORG-08). Corren en datos.InTenantTx (RLS filtra por tenant), después de
-- bloquear la empresa.

-- name: TipoDocumento :many
-- Cero o una fila: tipo activo del catálogo SUNAT 06.
SELECT codigo, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad
 WHERE codigo = @codigo AND activo;

-- name: EstablecimientosExistentes :many
SELECT id FROM establecimientos WHERE id = ANY(@ids::uuid[]);

-- name: UsuarioDuplicado :one
-- Otro usuario del tenant (no FALLIDO) con el email o el documento.
SELECT EXISTS (SELECT 1 FROM usuarios_empresa ue
                WHERE ue.email = @email::citext AND ue.estado <> 'FALLIDO'
                  AND ue.id <> @excluir::text)::boolean AS email,
       EXISTS (SELECT 1 FROM usuarios_empresa ud
                WHERE ud.tipo_documento = sqlc.narg('tipo_documento')::text
                  AND ud.numero_documento = sqlc.narg('numero_documento')::text
                  AND ud.estado <> 'FALLIDO' AND ud.id <> @excluir::text)::boolean AS documento;

-- name: InsertarUsuario :exec
INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, tipo_documento, numero_documento, telefono,
                              roles, todos_establecimientos, estado, version, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @email, @nombres, @apellidos, @tipo_documento, @numero_documento, @telefono,
        @roles, @todos_establecimientos, @estado, @version, @actor, @actor);

-- name: ConfirmarUsuario :execrows
-- design §6.2: el id de la operación pasa a ser el sub del IdP.
UPDATE usuarios_empresa
   SET id = @id, estado = @estado, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @op AND estado = 'PENDIENTE_IDP';

-- name: MarcarUsuarioFallido :exec
UPDATE usuarios_empresa
   SET estado = 'FALLIDO', actualizado_en = now()
 WHERE id = @op AND estado = 'PENDIENTE_IDP';

-- name: UsuarioParaActualizar :one
SELECT id, email::text AS email, nombres, apellidos, tipo_documento, numero_documento, telefono, roles,
       todos_establecimientos, estado, version
  FROM usuarios_empresa
 WHERE id = @id
   FOR UPDATE;

-- name: EstablecimientosDeUsuario :many
SELECT establecimiento_id FROM usuario_establecimientos WHERE usuario_id = @usuario_id ORDER BY establecimiento_id;

-- name: ActualizarUsuario :execrows
-- email: solo lo cambia el reconciliador (copia del IdP, design §6.4); los comandos guardan el actual.
UPDATE usuarios_empresa
   SET email = @email, nombres = @nombres, apellidos = @apellidos, tipo_documento = @tipo_documento,
       numero_documento = @numero_documento, telefono = @telefono, roles = @roles,
       todos_establecimientos = @todos_establecimientos, estado = @estado, version = @version,
       actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: BorrarEstablecimientosDeUsuario :exec
DELETE FROM usuario_establecimientos WHERE usuario_id = @usuario_id;

-- name: AsignarEstablecimientos :exec
INSERT INTO usuario_establecimientos (tenant_id, usuario_id, establecimiento_id)
SELECT @tenant_id, @usuario_id, unnest(@ids::uuid[]);

-- name: ContarOwnersActivos :one
SELECT count(*)
  FROM usuarios_empresa
 WHERE roles @> ARRAY['empresa-owner']::text[]
   AND estado IN ('INVITADO', 'ACTIVO');
