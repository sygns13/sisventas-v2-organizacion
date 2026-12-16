-- Usuarios de la empresa (03-organizacion T6, H-ORG-07; design §6.2): un alta compensada (FALLIDO) no
-- ocupa el email ni el documento, para poder reintentarla. Los UNIQUE de 00001 pasan a índices únicos
-- parciales (decisión de T6, R206).

-- +goose Up
ALTER TABLE usuarios_empresa
  DROP CONSTRAINT usuarios_empresa_tenant_id_email_key,
  DROP CONSTRAINT usuarios_empresa_tenant_id_tipo_documento_numero_documento_key;
CREATE UNIQUE INDEX usuarios_empresa_email ON usuarios_empresa (tenant_id, email) WHERE estado <> 'FALLIDO';
CREATE UNIQUE INDEX usuarios_empresa_documento ON usuarios_empresa (tenant_id, tipo_documento, numero_documento)
  WHERE estado <> 'FALLIDO';

-- +goose Down
DROP INDEX usuarios_empresa_documento;
DROP INDEX usuarios_empresa_email;
ALTER TABLE usuarios_empresa
  ADD CONSTRAINT usuarios_empresa_tenant_id_email_key UNIQUE (tenant_id, email),
  ADD CONSTRAINT usuarios_empresa_tenant_id_tipo_documento_numero_documento_key
    UNIQUE (tenant_id, tipo_documento, numero_documento);
