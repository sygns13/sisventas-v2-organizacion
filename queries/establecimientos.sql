-- Establecimientos (H-ORG-03). Corren en datos.InTenantTx: RLS filtra por tenant.

-- name: EstablecimientoParaActualizar :one
SELECT id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo,
       hereda_domicilio_fiscal, activo, version
  FROM establecimientos
 WHERE id = @id
   FOR UPDATE;

-- name: EstablecimientoDomicilioFiscal :many
-- El establecimiento 0000 (ORG-R6); a lo sumo uno por tenant (UNIQUE).
SELECT id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo,
       hereda_domicilio_fiscal, activo, version
  FROM establecimientos
 WHERE codigo_sunat = '0000'
   FOR UPDATE;

-- name: EstablecimientosDuplicados :one
-- Unicidad por empresa (L3, H-ORG-03). excluir = id propio en una modificación.
SELECT EXISTS (SELECT 1 FROM establecimientos e WHERE lower(e.nombre) = lower(@nombre::text) AND e.id <> @excluir) AS nombre,
       EXISTS (SELECT 1 FROM establecimientos e WHERE lower(e.codigo) = lower(@codigo::text) AND e.id <> @excluir) AS codigo,
       EXISTS (SELECT 1 FROM establecimientos e WHERE e.codigo_sunat = @codigo_sunat::text AND e.id <> @excluir) AS codigo_sunat;

-- name: ContarPuntosVentaActivos :one
SELECT count(*) FROM establecimientos WHERE activo AND es_punto_venta;

-- name: InsertarEstablecimiento :exec
INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen,
                              direccion, ubigeo, hereda_domicilio_fiscal, activo, version,
                              creado_por, actualizado_por)
VALUES (@id, @tenant_id, @nombre, @codigo, @codigo_sunat, @es_punto_venta, @es_almacen,
        @direccion, @ubigeo, @hereda_domicilio_fiscal, @activo, @version, @actor, @actor);

-- name: ActualizarEstablecimiento :execrows
UPDATE establecimientos
   SET nombre = @nombre, codigo = @codigo, codigo_sunat = @codigo_sunat,
       es_punto_venta = @es_punto_venta, es_almacen = @es_almacen, direccion = @direccion,
       ubigeo = @ubigeo, hereda_domicilio_fiscal = @hereda_domicilio_fiscal, activo = @activo,
       version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;
