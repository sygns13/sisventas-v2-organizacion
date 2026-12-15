-- Esquema de Organización (03-organizacion design §2; ADR-005, ADR-012, ADR-013).
-- Las tablas de plataforma (outbox, inbox, idempotencia, plataforma.habilitar_rls) las
-- aplica antes datos.Migrate desde libs-go (historial aparte).
-- Roles: organizacion_app (servicio, RLS), organizacion_relay (outbox) y
-- organizacion_plataforma (BYPASSRLS, solo orgctl; plataforma/postgres/init/20-roles-plataforma.sh).
-- El rol _app recibe DML en todas las tablas por los privilegios por defecto del owner:
-- al final se recortan los catálogos (solo lectura), la auditoría (solo alta) y altas_empresa.

-- +goose Up

-- citext y btree_gist son extensiones "trusted": las crea el owner de la database.
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- ---------------------------------------------------------------- catálogos globales
-- Sin tenant_id ni RLS. Datos: contratos/catalogos (copia en catalogos/), migración 00002.
CREATE TABLE departamentos (
  codigo char(2) PRIMARY KEY CHECK (codigo ~ '^[0-9]{2}$'),
  nombre text NOT NULL
);
CREATE TABLE provincias (
  codigo       char(4) PRIMARY KEY CHECK (codigo ~ '^[0-9]{4}$'),
  departamento char(2) NOT NULL REFERENCES departamentos,
  nombre       text NOT NULL,
  CHECK (left(codigo, 2) = departamento)
);
CREATE INDEX provincias_departamento ON provincias (departamento);
CREATE TABLE distritos (
  ubigeo    char(6) PRIMARY KEY CHECK (ubigeo ~ '^[0-9]{6}$'),
  provincia char(4) NOT NULL REFERENCES provincias,
  nombre    text NOT NULL,
  CHECK (left(ubigeo, 4) = provincia)
);
CREATE INDEX distritos_provincia ON distritos (provincia);
CREATE TABLE tipos_documento_identidad (       -- SUNAT catálogo 06
  codigo       text PRIMARY KEY CHECK (codigo ~ '^[0-9A-Z]$'),
  abreviatura  text NOT NULL,
  descripcion  text NOT NULL,
  longitud_min smallint CHECK (longitud_min > 0),
  longitud_max smallint CHECK (longitud_max > 0),
  solo_digitos boolean NOT NULL,
  activo       boolean NOT NULL DEFAULT true,
  CHECK (longitud_min IS NULL OR longitud_max IS NULL OR longitud_min <= longitud_max)
);

-- ---------------------------------------------------------------- tenant
CREATE TABLE empresas (
  id               uuid PRIMARY KEY,                        -- = tenant_id (UUIDv7)
  tenant_id        uuid GENERATED ALWAYS AS (id) STORED NOT NULL, -- para la política RLS común
  ruc              char(11) NOT NULL UNIQUE CHECK (ruc ~ '^[0-9]{11}$'),
  razon_social     text NOT NULL,
  nombre_comercial text,
  direccion_fiscal text NOT NULL,
  ubigeo           char(6) NOT NULL REFERENCES distritos (ubigeo),
  telefono         text,
  email            citext,
  logo_ref         text,                                    -- P-ORG-05
  estado           text NOT NULL CHECK (estado IN ('ACTIVA', 'SUSPENDIDA')),
  kc_org_id        text UNIQUE,                             -- organización en el IdP
  version          integer NOT NULL DEFAULT 1,              -- concurrencia optimista (ETag)
  legacy_id        integer UNIQUE,
  creado_en        timestamptz NOT NULL DEFAULT now(),
  actualizado_en   timestamptz NOT NULL DEFAULT now(),
  creado_por       text,
  actualizado_por  text
);
SELECT plataforma.habilitar_rls('empresas');

CREATE TABLE establecimientos (
  id                      uuid PRIMARY KEY,
  tenant_id               uuid NOT NULL REFERENCES empresas (id),
  nombre                  text NOT NULL,
  codigo                  text NOT NULL,
  codigo_sunat            char(4) NOT NULL CHECK (codigo_sunat ~ '^[0-9]{4}$'),
  es_punto_venta          boolean NOT NULL,
  es_almacen              boolean NOT NULL,
  direccion               text NOT NULL,
  ubigeo                  char(6) NOT NULL REFERENCES distritos (ubigeo),
  hereda_domicilio_fiscal boolean NOT NULL DEFAULT false,   -- ORG-R6
  activo                  boolean NOT NULL DEFAULT true,
  version                 integer NOT NULL DEFAULT 1,
  legacy_id               integer,
  creado_en               timestamptz NOT NULL DEFAULT now(),
  actualizado_en          timestamptz NOT NULL DEFAULT now(),
  creado_por              text,
  actualizado_por         text,
  CHECK (es_punto_venta OR es_almacen),
  UNIQUE (tenant_id, id),                                   -- destino de FK compuestas (mismo tenant)
  UNIQUE (tenant_id, codigo_sunat),
  UNIQUE (tenant_id, legacy_id)
);
CREATE UNIQUE INDEX establecimientos_nombre ON establecimientos (tenant_id, lower(nombre));   -- L3
CREATE UNIQUE INDEX establecimientos_codigo ON establecimientos (tenant_id, lower(codigo));   -- L3
SELECT plataforma.habilitar_rls('establecimientos');

CREATE TABLE tasas_impuesto (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES empresas (id),
  codigo_tributo text NOT NULL,                             -- 'IGV', 'IVAP'… (catálogo SUNAT 05: 11 T1)
  nombre         text NOT NULL,                             -- 'IGV 18 %'
  porcentaje     numeric(5,2) NOT NULL CHECK (porcentaje > 0 AND porcentaje < 100),   -- L7
  vigente_desde  date NOT NULL,
  vigente_hasta  date,
  predeterminada boolean NOT NULL DEFAULT false,
  version        integer NOT NULL DEFAULT 1,
  creado_en      timestamptz NOT NULL DEFAULT now(),
  creado_por     text,
  CHECK (vigente_hasta IS NULL OR vigente_hasta >= vigente_desde),
  -- Vigencias sin superponerse para el mismo tributo y nombre (H-ORG-04).
  CONSTRAINT tasas_vigencia_sin_solape EXCLUDE USING gist (
    tenant_id WITH =, codigo_tributo WITH =, nombre WITH =,
    daterange(vigente_desde, vigente_hasta, '[]') WITH &&),
  -- Una sola predeterminada por tributo en cada fecha.
  CONSTRAINT tasas_una_predeterminada EXCLUDE USING gist (
    tenant_id WITH =, codigo_tributo WITH =,
    daterange(vigente_desde, vigente_hasta, '[]') WITH &&) WHERE (predeterminada)
);
SELECT plataforma.habilitar_rls('tasas_impuesto');

CREATE TABLE modulos_empresa (                              -- ADR-014
  tenant_id       uuid NOT NULL REFERENCES empresas (id),
  modulo          text NOT NULL CHECK (modulo IN ('INVENTARIO', 'CAJA', 'COMPRAS', 'PROMOCIONES', 'FACTURACION_ELECTRONICA')),
  habilitado      boolean NOT NULL,
  actualizado_en  timestamptz NOT NULL DEFAULT now(),
  actualizado_por text,
  PRIMARY KEY (tenant_id, modulo)
);
SELECT plataforma.habilitar_rls('modulos_empresa');

CREATE TABLE preferencias_empresa (                         -- configuración tipada (H-ORG-06)
  tenant_id              uuid PRIMARY KEY REFERENCES empresas (id),
  impresion_copias       smallint NOT NULL DEFAULT 1 CHECK (impresion_copias BETWEEN 0 AND 5),   -- L8
  impresion_vista_previa boolean NOT NULL DEFAULT true,
  impresion_formato      text NOT NULL DEFAULT 'TICKET_80MM' CHECK (impresion_formato IN ('TICKET_80MM', 'A4')),
  mfa_obligatorio_admins boolean NOT NULL DEFAULT true,
  moneda_predeterminada  char(3) NOT NULL DEFAULT 'PEN' CHECK (moneda_predeterminada IN ('PEN')),
  version                integer NOT NULL DEFAULT 1,
  actualizado_en         timestamptz NOT NULL DEFAULT now(),
  actualizado_por        text
);
SELECT plataforma.habilitar_rls('preferencias_empresa');

CREATE TABLE usuarios_empresa (                             -- perfil; identidad en el IdP
  id                     text NOT NULL,                     -- sub del IdP (varias empresas, R53)
  tenant_id              uuid NOT NULL REFERENCES empresas (id),
  email                  citext NOT NULL,                   -- copia; fuente de verdad: IdP
  nombres                text NOT NULL,
  apellidos              text NOT NULL,
  tipo_documento         text REFERENCES tipos_documento_identidad (codigo),
  numero_documento       text,
  telefono               text,
  roles                  text[] NOT NULL,                   -- copia reconciliada con el IdP (§6.4)
  todos_establecimientos boolean NOT NULL DEFAULT false,
  estado                 text NOT NULL CHECK (estado IN ('PENDIENTE_IDP', 'INVITADO', 'ACTIVO', 'INACTIVO', 'FALLIDO')),
  version                integer NOT NULL DEFAULT 1,
  legacy_id              integer,
  creado_en              timestamptz NOT NULL DEFAULT now(),
  actualizado_en         timestamptz NOT NULL DEFAULT now(),
  creado_por             text,
  actualizado_por        text,
  PRIMARY KEY (tenant_id, id),                              -- perfil y roles por empresa (R53)
  UNIQUE (tenant_id, email),
  UNIQUE (tenant_id, tipo_documento, numero_documento),
  CHECK ((tipo_documento IS NULL) = (numero_documento IS NULL))
);
SELECT plataforma.habilitar_rls('usuarios_empresa');

-- PK y FK con tenant_id: no se puede asignar un establecimiento de otra empresa (R53; aprobado en T2).
CREATE TABLE usuario_establecimientos (
  tenant_id          uuid NOT NULL,
  usuario_id         text NOT NULL,
  establecimiento_id uuid NOT NULL,
  PRIMARY KEY (tenant_id, usuario_id, establecimiento_id),
  FOREIGN KEY (tenant_id, usuario_id) REFERENCES usuarios_empresa (tenant_id, id),
  FOREIGN KEY (tenant_id, establecimiento_id) REFERENCES establecimientos (tenant_id, id)
);
CREATE INDEX usuario_establecimientos_establecimiento ON usuario_establecimientos (tenant_id, establecimiento_id);
SELECT plataforma.habilitar_rls('usuario_establecimientos');

CREATE TABLE auditoria_configuracion (                      -- ORG-R8: solo alta
  id         uuid PRIMARY KEY,
  tenant_id  uuid NOT NULL,
  actor      text NOT NULL,
  accion     text NOT NULL,
  entidad    text NOT NULL,
  entidad_id text NOT NULL,
  antes      jsonb,
  despues    jsonb,
  trace_id   text,
  creado_en  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX auditoria_configuracion_entidad ON auditoria_configuracion (tenant_id, entidad, entidad_id, creado_en);
SELECT plataforma.habilitar_rls('auditoria_configuracion');

CREATE TABLE altas_empresa (                                -- avance de orgctl (H-ORG-02); sin RLS
  ruc            char(11) PRIMARY KEY CHECK (ruc ~ '^[0-9]{11}$'),
  paso           text NOT NULL,
  estado         text NOT NULL,
  detalle        jsonb,
  iniciado_en    timestamptz NOT NULL DEFAULT now(),
  actualizado_en timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- privilegios
-- +goose StatementBegin
DO $$
DECLARE
  app  text := current_database() || '_app';
  plat text := current_database() || '_plataforma';
BEGIN
  -- Servicio: catálogos de solo lectura, auditoría solo alta, altas_empresa sin acceso.
  EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON departamentos, provincias, distritos, tipos_documento_identidad FROM %I', app);
  EXECUTE format('REVOKE UPDATE, DELETE, TRUNCATE ON auditoria_configuracion FROM %I', app);
  EXECUTE format('REVOKE ALL ON altas_empresa FROM %I', app);

  -- orgctl (BYPASSRLS): alta de empresas y datos sembrados, sin borrar (ORG-R3) salvo
  -- asignaciones de establecimientos y su propio avance; encola eventos en el outbox.
  EXECUTE format('GRANT SELECT ON departamentos, provincias, distritos, tipos_documento_identidad TO %I', plat);
  EXECUTE format('GRANT SELECT, INSERT, UPDATE ON empresas, establecimientos, tasas_impuesto, modulos_empresa,
                  preferencias_empresa, usuarios_empresa, usuario_establecimientos TO %I', plat);
  EXECUTE format('GRANT DELETE ON usuario_establecimientos TO %I', plat);
  EXECUTE format('GRANT SELECT, INSERT ON auditoria_configuracion TO %I', plat);
  EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON altas_empresa TO %I', plat);
  EXECUTE format('GRANT INSERT ON outbox TO %I', plat);
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('REVOKE INSERT ON outbox FROM %I', current_database() || '_plataforma');
END
$$;
-- +goose StatementEnd
DROP TABLE altas_empresa;
DROP TABLE auditoria_configuracion;
DROP TABLE usuario_establecimientos;
DROP TABLE usuarios_empresa;
DROP TABLE preferencias_empresa;
DROP TABLE modulos_empresa;
DROP TABLE tasas_impuesto;
DROP TABLE establecimientos;
DROP TABLE empresas;
DROP TABLE tipos_documento_identidad;
DROP TABLE distritos;
DROP TABLE provincias;
DROP TABLE departamentos;
DROP EXTENSION IF EXISTS btree_gist;
DROP EXTENSION IF EXISTS citext;
