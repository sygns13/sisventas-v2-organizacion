// Integración con PostgreSQL en Testcontainers (libs-go/testkit): esquema de
// Organización, RLS entre tenants, privilegios por rol, catálogos y
// reversibilidad de las migraciones (03-organizacion T2). Se omite con -short.
package integracion_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/migrations"
)

// Conteos de los catálogos versionados (contratos/catalogos/catalogos.json):
// ubigeo INEI 2022 y SUNAT catálogo 06.
var conteosCatalogos = map[string]int{
	"departamentos":             25,
	"provincias":                196,
	"distritos":                 1891,
	"tipos_documento_identidad": 13,
}

var catalogos = []string{"departamentos", "provincias", "distritos", "tipos_documento_identidad"}

// tablaTenant: tabla de negocio con tenant_id y cómo sembrar una fila de un
// tenant (como organizacion_plataforma, que es BYPASSRLS) y modificarla.
type tablaTenant struct {
	nombre     string
	sembrar    string // {T} = tenant_id, {E} = establecimiento, {U} = usuario (ids fijos de ids(tenant))
	actualizar string // SET … (sin WHERE)
	soloAlta   bool   // auditoría: la app no puede UPDATE ni DELETE
}

// ids deterministas por tenant (sufijo de la UUID del tenant).
func ids(t uuid.UUID) (est, usuario string) {
	s := t.String()
	return "0193a1c0-0000-7000-8000-1000000000" + s[len(s)-2:], "sub-" + s[len(s)-2:]
}

var tablasTenant = []tablaTenant{
	{nombre: "empresas",
		sembrar: `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
		          VALUES ('{T}', '201000000' || translate(right('{T}'::text, 2), 'abcdef', '123456'), 'Empresa ' || right('{T}'::text, 1), 'Av. Siempre Viva 1', '150101', 'ACTIVA')`,
		actualizar: "razon_social = 'X'"},
	{nombre: "establecimientos",
		sembrar: `INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo)
		          VALUES ('{E}', '{T}', 'Principal', 'P', '0000', true, true, 'Av. Siempre Viva 1', '150101')`,
		actualizar: "nombre = 'X'"},
	{nombre: "tasas_impuesto",
		sembrar: `INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde, predeterminada)
		          VALUES (gen_random_uuid(), '{T}', 'IGV', 'IGV 18 %', 18.00, '2020-01-01', true)`,
		actualizar: "nombre = 'X'"},
	{nombre: "modulos_empresa",
		sembrar:    `INSERT INTO modulos_empresa (tenant_id, modulo, habilitado) VALUES ('{T}', 'CAJA', true)`,
		actualizar: "habilitado = false"},
	{nombre: "preferencias_empresa",
		sembrar:    `INSERT INTO preferencias_empresa (tenant_id) VALUES ('{T}')`,
		actualizar: "impresion_copias = 2"},
	{nombre: "usuarios_empresa",
		sembrar: `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, tipo_documento, numero_documento, roles, estado)
		          VALUES ('{U}', '{T}', '{U}' || '@empresa.pe', 'Ana', 'Pérez', '1', '4000000' || translate(right('{T}'::text, 1), 'abcdef', '123456'), ARRAY['vendedor'], 'ACTIVO')`,
		actualizar: "nombres = 'X'"},
	{nombre: "usuario_establecimientos",
		sembrar:    `INSERT INTO usuario_establecimientos (tenant_id, usuario_id, establecimiento_id) VALUES ('{T}', '{U}', '{E}')`,
		actualizar: "usuario_id = usuario_id"},
	{nombre: "auditoria_configuracion",
		sembrar: `INSERT INTO auditoria_configuracion (id, tenant_id, actor, accion, entidad, entidad_id)
		          VALUES (gen_random_uuid(), '{T}', 'orgctl', 'CREAR', 'empresa', '{T}'::text)`,
		actualizar: "actor = 'X'", soloAlta: true},
}

// sql: sembrar con los ids del tenant (constantes de prueba, sin entrada externa).
func (tb tablaTenant) sql(tid uuid.UUID) string {
	est, usr := ids(tid)
	return strings.NewReplacer("{T}", tid.String(), "{E}", est, "{U}", usr).Replace(tb.sembrar)
}

type entorno struct {
	bd   *testkit.BD
	app  *pgxpool.Pool
	plat *pgxpool.Pool
}

func nuevoEntorno(t *testing.T) entorno {
	t.Helper()
	bd := testkit.Postgres(t).BDConPlataforma(t)
	bd.Migrar(t, migrations.FS)
	return entorno{bd: bd, app: testkit.Pool(t, bd.App), plat: testkit.Pool(t, bd.Plataforma)}
}

// sembrar crea una fila por tabla para cada tenant, como orgctl (plataforma).
func (e entorno) sembrar(t *testing.T, tenants ...uuid.UUID) {
	t.Helper()
	for _, tid := range tenants {
		for _, tb := range tablasTenant {
			if _, err := e.plat.Exec(t.Context(), tb.sql(tid)); err != nil {
				t.Fatalf("sembrar %s (%s): %v", tb.nombre, tid, err)
			}
		}
	}
}

// enTenant ejecuta fn con la app (organizacion_app) en una tx del tenant.
func (e entorno) enTenant(ctx context.Context, tid uuid.UUID, fn func(tx pgx.Tx) error) error {
	return datos.InTenantTx(tenant.With(ctx, tid), e.app, fn)
}

func esRLS(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == datos.CodigoSinPrivilegio && strings.Contains(pg.Message, "row-level security")
}

// RLS: el tenant A no ve ni modifica filas del tenant B en ninguna tabla.
func TestRLS_AislamientoEntreTenants(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	e.sembrar(t, tA, tB)
	ctx := t.Context()

	for _, tb := range tablasTenant {
		t.Run(tb.nombre, func(t *testing.T) {
			// Lectura: solo las filas propias.
			var total, ajenas int
			err := e.enTenant(ctx, tA, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, fmt.Sprintf(
					"SELECT count(*), count(*) FILTER (WHERE tenant_id <> $1) FROM %s", tb.nombre), tA).Scan(&total, &ajenas)
			})
			if err != nil || total != 1 || ajenas != 0 {
				t.Fatalf("A ve %d filas (%d ajenas), err=%v", total, ajenas, err)
			}

			// Sin tenant en la sesión: cero filas.
			if err := e.app.QueryRow(ctx, "SELECT count(*) FROM "+tb.nombre).Scan(&total); err != nil || total != 0 {
				t.Fatalf("sin tenant ve %d filas, err=%v", total, err)
			}

			// UPDATE y DELETE sobre las de B: 0 filas (o sin privilegio en la auditoría).
			for _, sentencia := range []string{
				fmt.Sprintf("UPDATE %s SET %s WHERE tenant_id = $1", tb.nombre, tb.actualizar),
				fmt.Sprintf("DELETE FROM %s WHERE tenant_id = $1", tb.nombre),
			} {
				var n int64
				err := e.enTenant(ctx, tA, func(tx pgx.Tx) error {
					tag, err := tx.Exec(ctx, sentencia, tB)
					n = tag.RowsAffected()
					return err
				})
				switch {
				case tb.soloAlta && datos.EsCodigo(err, datos.CodigoSinPrivilegio):
				case err != nil:
					t.Fatalf("%s: %v", sentencia, err)
				case n != 0:
					t.Fatalf("%s: A modificó %d filas de B", sentencia, n)
				}
			}

			// INSERT con tenant_id de B: lo rechaza la política (WITH CHECK).
			err = e.enTenant(ctx, tA, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, insertParaTenant(tb), tB)
				return err
			})
			if !esRLS(err) {
				t.Fatalf("INSERT con tenant de B: se esperaba violación de RLS, fue %v", err)
			}
		})
	}

	// Las filas de B siguen intactas (vistas por plataforma, BYPASSRLS).
	for _, tb := range tablasTenant {
		var n int
		if err := e.plat.QueryRow(ctx, "SELECT count(*) FROM "+tb.nombre+" WHERE tenant_id = $1", tB).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: B tiene %d filas, err=%v", tb.nombre, n, err)
		}
	}
}

// insertParaTenant: una fila nueva válida para la tabla con tenant $1.
func insertParaTenant(tb tablaTenant) string {
	switch tb.nombre {
	case "empresas":
		return `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
		        VALUES ($1, '20999999999', 'Otra', 'Dir', '150101', 'ACTIVA')`
	case "establecimientos":
		return `INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo)
		        VALUES (gen_random_uuid(), $1, 'Otro', 'O', '0009', true, false, 'Dir', '150101')`
	case "usuarios_empresa":
		return `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, estado)
		        VALUES ('sub-x', $1, 'x@empresa.pe', 'X', 'Y', ARRAY['vendedor'], 'INVITADO')`
	case "usuario_establecimientos":
		return `INSERT INTO usuario_establecimientos (tenant_id, usuario_id, establecimiento_id)
		        VALUES ($1, 'sub-0b', '0193a1c0-0000-7000-8000-10000000000b')`
	case "modulos_empresa":
		return `INSERT INTO modulos_empresa (tenant_id, modulo, habilitado) VALUES ($1, 'COMPRAS', true)`
	case "preferencias_empresa":
		return `INSERT INTO preferencias_empresa (tenant_id, impresion_copias) VALUES ($1, 3)`
	case "tasas_impuesto":
		return `INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde)
		        VALUES (gen_random_uuid(), $1, 'IGV', 'IGV 10,5 %', 10.50, '2020-01-01')`
	default:
		return strings.NewReplacer("'{T}'::text", "'x'", "'{T}'", "$1").Replace(tb.sembrar)
	}
}

// La app sí opera sobre su propio tenant (incluida su empresa, con tenant_id
// generado = id) y la auditoría es solo alta.
func TestRLS_OperacionesDelPropioTenant(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	tid := uuid.Must(uuid.NewV7())

	err := e.enTenant(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertParaTenant(tablasTenant[0]), tid); err != nil {
			return fmt.Errorf("empresa: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE empresas SET razon_social = 'Nueva', version = version + 1`); err != nil {
			return fmt.Errorf("update empresa: %w", err)
		}
		_, err := tx.Exec(ctx, tablasTenant[7].sql(tid))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"UPDATE auditoria_configuracion SET actor = 'x'", "DELETE FROM auditoria_configuracion"} {
		err := e.enTenant(ctx, tid, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, s); return err })
		if !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
			t.Errorf("%s: se esperaba sin privilegio, fue %v", s, err)
		}
	}
}

// Toda tabla de public con tenant_id tiene RLS habilitada y forzada.
func TestRLS_TodasLasTablasConTenant(t *testing.T) {
	e := nuevoEntorno(t)
	rows, err := e.plat.Query(t.Context(), `
		SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'public' AND c.relkind = 'r'
		   AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)`)
	if err != nil {
		t.Fatal(err)
	}
	vistas := map[string]bool{}
	for rows.Next() {
		var nombre string
		var rls, forzada bool
		if err := rows.Scan(&nombre, &rls, &forzada); err != nil {
			t.Fatal(err)
		}
		vistas[nombre] = true
		if !rls || !forzada {
			t.Errorf("%s: RLS=%v forzada=%v", nombre, rls, forzada)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, tb := range tablasTenant {
		if !vistas[tb.nombre] {
			t.Errorf("%s no aparece como tabla con tenant_id", tb.nombre)
		}
	}
}

// Catálogos: conteos esperados; la app los lee pero no puede escribirlos.
func TestCatalogos(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	for tabla, esperado := range conteosCatalogos {
		var n int
		if err := e.app.QueryRow(ctx, "SELECT count(*) FROM "+tabla).Scan(&n); err != nil || n != esperado {
			t.Errorf("%s: %d filas (se esperan %d), err=%v", tabla, n, esperado, err)
		}
	}
	var lima, dni string
	if err := e.app.QueryRow(ctx, `
		SELECT d.nombre || '/' || p.nombre || '/' || dp.nombre
		  FROM distritos d JOIN provincias p ON p.codigo = d.provincia JOIN departamentos dp ON dp.codigo = p.departamento
		 WHERE d.ubigeo = '150101'`).Scan(&lima); err != nil || lima != "LIMA/LIMA/LIMA" {
		t.Errorf("ubigeo 150101 = %q, err=%v", lima, err)
	}
	if err := e.app.QueryRow(ctx, `SELECT abreviatura FROM tipos_documento_identidad
		WHERE codigo = '1' AND longitud_min = 8 AND longitud_max = 8 AND solo_digitos`).Scan(&dni); err != nil || dni != "DNI" {
		t.Errorf("tipo 1 = %q, err=%v", dni, err)
	}

	// Consultas sqlc (queries/catalogos.sql) con el rol de la app.
	q := sqlc.New(e.app)
	if provs, err := q.ListarProvincias(ctx, "15"); err != nil || len(provs) != 10 {
		t.Errorf("provincias de Lima: %d, err=%v", len(provs), err)
	}
	if dists, err := q.ListarDistritos(ctx, "1501"); err != nil || len(dists) != 43 {
		t.Errorf("distritos de Lima Metropolitana: %d, err=%v", len(dists), err)
	}
	if ok, err := q.ExisteDistrito(ctx, "999999"); err != nil || ok {
		t.Errorf("ubigeo 999999 existe=%v, err=%v", ok, err)
	}
	if tipos, err := q.ListarTiposDocumentoIdentidad(ctx); err != nil || len(tipos) != 13 {
		t.Errorf("tipos de documento: %d, err=%v", len(tipos), err)
	}

	for _, tabla := range catalogos {
		for _, s := range []string{
			"INSERT INTO " + tabla + " SELECT * FROM " + tabla + " LIMIT 1",
			"UPDATE " + tabla + " SET nombre = nombre",
			"DELETE FROM " + tabla,
			"TRUNCATE " + tabla + " CASCADE",
		} {
			if tabla == "tipos_documento_identidad" {
				s = strings.Replace(s, "nombre = nombre", "descripcion = descripcion", 1)
			}
			for nombre, pool := range map[string]*pgxpool.Pool{"app": e.app, "plataforma": e.plat} {
				_, err := pool.Exec(ctx, s)
				if !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
					t.Errorf("%s: %s: se esperaba sin privilegio, fue %v", nombre, s, err)
				}
			}
		}
	}
}

// altas_empresa: sin RLS y solo para organizacion_plataforma.
func TestAltasEmpresa_SoloPlataforma(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	if _, err := e.plat.Exec(ctx, `INSERT INTO altas_empresa (ruc, paso, estado) VALUES ('20100000001', 'ORG_IDP', 'EN_CURSO')`); err != nil {
		t.Fatal(err)
	}
	err := e.enTenant(ctx, testkit.TenantA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT * FROM altas_empresa")
		return err
	})
	if !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("app sobre altas_empresa: se esperaba sin privilegio, fue %v", err)
	}
	// El rol de plataforma puede encolar eventos, pero no tiene DDL.
	if _, err := e.plat.Exec(ctx, "ALTER TABLE empresas ADD COLUMN x int"); !datos.EsCodigo(err, "42501") {
		t.Fatalf("plataforma con DDL: %v", err)
	}
}

// Restricciones del modelo: asignación de establecimiento de otra empresa,
// vigencias superpuestas y dos predeterminadas.
func TestRestricciones(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	e.sembrar(t, tA, tB)
	ctx := t.Context()
	estB, _ := ids(tB)
	_, usrA := ids(tA)

	casos := map[string]struct{ sql, codigo string }{
		"establecimiento de otra empresa": {fmt.Sprintf(`INSERT INTO usuario_establecimientos VALUES ('%s', '%s', '%s')`, tA, usrA, estB), "23503"},
		"vigencias superpuestas": {fmt.Sprintf(`INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde)
			VALUES (gen_random_uuid(), '%s', 'IGV', 'IGV 18 %%', 18, '2024-01-01')`, tA), "23P01"},
		"dos predeterminadas": {fmt.Sprintf(`INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde, predeterminada)
			VALUES (gen_random_uuid(), '%s', 'IGV', 'IGV 10,5 %%', 10.5, '2024-01-01', true)`, tA), "23P01"},
		"nombre de establecimiento repetido (mayúsculas)": {fmt.Sprintf(`INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo)
			VALUES (gen_random_uuid(), '%s', 'PRINCIPAL', 'Z', '0005', true, false, 'Dir', '150101')`, tA), datos.CodigoUnico},
		"ubigeo inexistente": {fmt.Sprintf(`UPDATE empresas SET ubigeo = '999999' WHERE id = '%s'`, tA), "23503"},
		"sin función":        {fmt.Sprintf(`UPDATE establecimientos SET es_punto_venta = false, es_almacen = false WHERE tenant_id = '%s'`, tA), "23514"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			_, err := e.plat.Exec(ctx, c.sql)
			if !datos.EsCodigo(err, c.codigo) {
				t.Fatalf("se esperaba %s, fue %v", c.codigo, err)
			}
		})
	}
	// Una tasa no predeterminada con otro nombre sí convive con la de 18 %.
	if _, err := e.plat.Exec(ctx, fmt.Sprintf(`INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde)
		VALUES (gen_random_uuid(), '%s', 'IGV', 'IGV 10,5 %%', 10.5, '2024-01-01')`, tA)); err != nil {
		t.Fatal(err)
	}
}

// mfa_requerido (00003, R54): la app la ejecuta y ve el resultado entre
// empresas (SECURITY DEFINER) sin poder leer las filas de otro tenant; solo
// la app tiene EXECUTE. Las versiones por tenant arrancan en 1 (R191).
func TestMfaRequerido_FuncionEntreEmpresas(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	e.sembrar(t, tA, tB)
	ctx := t.Context()
	for _, s := range []string{
		fmt.Sprintf(`INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, estado)
		             VALUES ('admin-b', '%s', 'admin-b@empresa.pe', 'Ana', 'Ruiz', ARRAY['empresa-admin'], 'ACTIVO')`, tB),
		fmt.Sprintf(`UPDATE preferencias_empresa SET mfa_obligatorio_admins = false WHERE tenant_id = '%s'`, tA),
	} {
		if _, err := e.plat.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	_, vendedorA := ids(tA)
	err := e.enTenant(ctx, tA, func(tx pgx.Tx) error {
		var adminB, vendedor, nadie bool
		if err := tx.QueryRow(ctx, `SELECT mfa_requerido('admin-b'), mfa_requerido($1), mfa_requerido('nadie')`, vendedorA).
			Scan(&adminB, &vendedor, &nadie); err != nil {
			return err
		}
		if !adminB || vendedor || nadie {
			t.Errorf("admin-b=%v vendedor=%v nadie=%v", adminB, vendedor, nadie)
		}
		var visibles int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM usuarios_empresa WHERE id = 'admin-b'`).Scan(&visibles); err != nil || visibles != 0 {
			t.Errorf("la app ve %d filas de otro tenant (%v)", visibles, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.plat.Exec(ctx, `SELECT mfa_requerido('admin-b')`); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("plataforma ejecuta la función: %v", err)
	}
	var vt, vm int
	if err := e.plat.QueryRow(ctx, `SELECT version_tasas, version_modulos FROM empresas WHERE id = $1`, tA).Scan(&vt, &vm); err != nil || vt != 1 || vm != 1 {
		t.Fatalf("versiones iniciales %d %d %v", vt, vm, err)
	}
}

// empresas_ids() (00005, T7): la app lista todos los tenants (reconciliador y
// snapshots "todos") sin ver sus filas; el resto de los roles no la ejecuta.
func TestEmpresasIDs_Funcion(t *testing.T) {
	e := nuevoEntorno(t)
	e.sembrar(t, testkit.TenantA, testkit.TenantB)
	ctx := t.Context()
	got, err := sqlc.New(e.app).EmpresasIDs(ctx)
	if err != nil || len(got) != 2 || got[0] != testkit.TenantA || got[1] != testkit.TenantB {
		t.Fatalf("empresas_ids = %v, %v", got, err)
	}
	err = e.enTenant(ctx, testkit.TenantA, func(tx pgx.Tx) error {
		var visibles int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM empresas`).Scan(&visibles); err != nil || visibles != 1 {
			t.Errorf("con la función, la app sigue viendo solo su empresa: %d (%v)", visibles, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for nombre, dsn := range map[string]string{"plataforma": e.bd.Plataforma, "relay": e.bd.Relay} {
		if _, err := testkit.Pool(t, dsn).Exec(ctx, `SELECT empresas_ids()`); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
			t.Errorf("%s ejecuta empresas_ids(): %v", nombre, err)
		}
	}
}

// Las migraciones del servicio bajan hasta 0 y vuelven a subir (desarrollo),
// sin tocar las de plataforma.
func TestMigraciones_Reversibles(t *testing.T) {
	e := nuevoEntorno(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	p := proveedor(t, e.bd.Owner)
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.plat.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'
		AND tablename IN ('empresas', 'distritos', 'altas_empresa')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tras bajar quedan %d tablas, err=%v", n, err)
	}
	if err := e.plat.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'outbox'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("outbox (plataforma) debe seguir: %d, err=%v", n, err)
	}

	if err := datos.Migrate(ctx, e.bd.Owner, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if err := e.app.QueryRow(ctx, "SELECT count(*) FROM distritos").Scan(&n); err != nil || n != conteosCatalogos["distritos"] {
		t.Fatalf("tras subir: %d distritos, err=%v", n, err)
	}
	// Los privilegios se restablecen al subir.
	if _, err := e.app.Exec(ctx, "DELETE FROM distritos"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("app borra catálogos tras re-migrar: %v", err)
	}
}

func proveedor(t *testing.T, dsn string) *goose.Provider {
	t.Helper()
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cc)
	t.Cleanup(func() { _ = db.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS,
		goose.WithTableName(datos.Esquema+".goose_db_version"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
