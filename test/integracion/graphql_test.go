// Integración del subgrafo GraphQL (03-organizacion T8, design §3.3):
// HTTP real (httpapi.Rutas con /graphql) → resolvers → PostgreSQL (RLS) con
// dos tenants; una petición por pantalla de requirements §7; consultas SQL
// por petición constantes (DataLoader, sin N+1); p95 (ORG-NF1) con 50
// establecimientos y 200 usuarios en el tenant A.
package integracion_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

// contadorSQL cuenta las sentencias enviadas a PostgreSQL (BEGIN, COMMIT y
// set_config incluidos).
type contadorSQL struct{ n atomic.Int64 }

func (c *contadorSQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *contadorSQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type subgrafo struct {
	*api
	h   http.Handler // httpapi.Rutas con /graphql sobre un pool contado
	sql *contadorSQL
}

// nuevoSubgrafo: empresas A y B de nuevaAPI; A con 50 establecimientos y 200
// usuarios (los impares con "todos", los pares con DNI y los tres primeros
// establecimientos); B con un usuario.
func nuevoSubgrafo(t *testing.T) *subgrafo {
	t.Helper()
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.exec(t, `INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta, es_almacen, direccion, ubigeo, activo)
	           SELECT gen_random_uuid(), $1, 'Local ' || lpad(i::text, 2, '0'), 'L' || i, lpad(i::text, 4, '0'), i % 3 <> 0, true,
	                  'Jr. Comercio ' || i, (SELECT ubigeo FROM distritos ORDER BY ubigeo OFFSET i * 37 LIMIT 1), i % 10 <> 0
	             FROM generate_series(1, 49) i`, tA)
	a.exec(t, `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, tipo_documento, numero_documento, telefono,
	             roles, todos_establecimientos, estado)
	           SELECT 'sub-a-' || lpad(i::text, 3, '0'), $1, 'usuario' || i || '@a.pe', 'Nombre' || i, 'Apellido ' || lpad(i::text, 3, '0'),
	                  CASE WHEN i % 2 = 0 THEN '1' END, CASE WHEN i % 2 = 0 THEN lpad(i::text, 8, '0') END, '9' || lpad(i::text, 8, '0'),
	                  CASE WHEN i = 1 THEN ARRAY['empresa-owner'] ELSE ARRAY['vendedor'] END, i % 2 = 1,
	                  (ARRAY['ACTIVO', 'ACTIVO', 'ACTIVO', 'INVITADO', 'INACTIVO'])[1 + i % 5]
	             FROM generate_series(1, 200) i`, tA)
	a.exec(t, `INSERT INTO usuario_establecimientos (tenant_id, usuario_id, establecimiento_id)
	           SELECT u.tenant_id, u.id, e.id
	             FROM usuarios_empresa u
	            CROSS JOIN LATERAL (SELECT id FROM establecimientos WHERE tenant_id = u.tenant_id ORDER BY codigo_sunat LIMIT 3) e
	            WHERE u.tenant_id = $1 AND NOT u.todos_establecimientos`, tA)
	a.exec(t, `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, todos_establecimientos, estado)
	           VALUES ('sub-b-001', $1, 'b@b.pe', 'Bruno', 'Bravo', ARRAY['empresa-admin'], true, 'ACTIVO')`, tB)

	s := &subgrafo{api: a, sql: &contadorSQL{}}
	cfg, err := pgxpool.ParseConfig(a.bd.App)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = s.sql
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: a.aut,
		Idempotencia:  idem.Middleware(a.app, idem.Opciones{}),
		Organizacion:  aplicacion.NuevoServicio(pg.NuevoRepositorio(a.app), a.identidad),
		GraphQL:       graphqlapi.Handler(aplicacion.NuevasConsultas(pg.NuevoLector(pool))),
	}))
	return s
}

type gqlResp struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (r gqlResp) codigo() string {
	if len(r.Errors) == 0 {
		return ""
	}
	c, _ := r.Errors[0].Extensions["code"].(string)
	return c
}

func (s *subgrafo) post(t testing.TB, token, consulta string, vars map[string]any) (*httptest.ResponseRecorder, gqlResp) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"query": consulta, "variables": vars})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, httpapi.RutaGraphQL, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	var r gqlResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
	}
	return rec, r
}

// gql exige 200 sin errores y devuelve data.
func (s *subgrafo) gql(t testing.TB, token, consulta string, vars map[string]any) map[string]any {
	t.Helper()
	rec, r := s.post(t, token, consulta, vars)
	if rec.Code != http.StatusOK || len(r.Errors) > 0 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	return r.Data
}

// sqlDe cuenta las sentencias SQL de una petición.
func (s *subgrafo) sqlDe(t testing.TB, token, consulta string, vars map[string]any) int64 {
	t.Helper()
	antes := s.sql.n.Load()
	s.gql(t, token, consulta, vars)
	return s.sql.n.Load() - antes
}

func (s *subgrafo) usuario(tid uuid.UUID, sub string, roles ...string) string {
	return s.idp.Firmar(s.idp.Usuario(tid, roles...).Con("sub", sub))
}

func lista(v any) []any { l, _ := v.([]any); return l }

func campo(v any, claves ...string) any {
	for _, k := range claves {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

// Pantallas de requirements §7: cada una se resuelve con una petición.
var pantallas = map[string]string{
	"Configuración › Empresa": `query Configuracion_Empresa {
	  empresaActual { id ruc razonSocial nombreComercial direccionFiscal telefono email version
	    ubigeo { ubigeo nombre provincia { codigo nombre departamento { codigo nombre } } } }
	  departamentos { codigo nombre }
	}`,
	"Configuración › Establecimientos": `query Configuracion_Establecimientos {
	  establecimientos { id nombre codigo codigoSunat esPuntoVenta esAlmacen direccion activo version
	    ubigeo { ubigeo nombre provincia { codigo nombre departamento { codigo nombre } } } }
	  departamentos { codigo nombre }
	}`,
	"Configuración › Impuestos": `query Configuracion_Impuestos {
	  tasasImpuesto { id codigoTributo nombre porcentaje vigenteDesde vigenteHasta predeterminada }
	  horaServidor
	}`,
	"Configuración › Módulos":      `query Configuracion_Modulos { modulos { inventario caja compras promociones facturacionElectronica version } }`,
	"Configuración › Preferencias": `query Configuracion_Preferencias { preferencias { impresionCopias impresionVistaPrevia impresionFormato mfaObligatorioAdmins monedaPredeterminada version } }`,
	"Configuración › Usuarios": `query Configuracion_Usuarios($buscar: String, $pagina: Int, $tamano: Int) {
	  usuariosEmpresa(buscar: $buscar, pagina: $pagina, tamano: $tamano) {
	    total pagina tamano
	    items { id email nombres apellidos numeroDocumento telefono roles todosEstablecimientos estado version
	      tipoDocumento { codigo abreviatura }
	      establecimientos { id nombre codigoSunat ubigeo { nombre } } }
	  }
	  establecimientos(activos: true) { id nombre codigoSunat }
	  rolesAsignables { codigo nombre descripcion }
	  tiposDocumentoIdentidad { codigo abreviatura descripcion longitudMin longitudMax soloDigitos }
	}`,
}

func TestGraphQL_PantallasUnaPeticion(t *testing.T) {
	s := nuevoSubgrafo(t)
	owner := s.usuario(testkit.TenantA, "sub-a-001", "empresa-owner")
	for nombre, consulta := range pantallas {
		t.Run(nombre, func(t *testing.T) {
			d := s.gql(t, owner, consulta, map[string]any{"tamano": 20})
			switch nombre {
			case "Configuración › Empresa":
				if campo(d, "empresaActual", "ruc") != "20100000001" ||
					campo(d, "empresaActual", "ubigeo", "provincia", "departamento", "codigo") != "02" ||
					len(lista(d["departamentos"])) != 25 {
					t.Fatalf("empresa: %v", d)
				}
			case "Configuración › Establecimientos":
				if es := lista(d["establecimientos"]); len(es) != 50 || campo(es[0], "codigoSunat") != "0000" {
					t.Fatalf("establecimientos: %d", len(es))
				}
			case "Configuración › Impuestos":
				if ts := lista(d["tasasImpuesto"]); len(ts) != 1 || campo(ts[0], "porcentaje") != "18.00" || campo(ts[0], "vigenteDesde") != "2020-01-01" {
					t.Fatalf("tasas: %v", ts)
				}
			case "Configuración › Módulos":
				if campo(d, "modulos", "inventario") != true || campo(d, "modulos", "version") != 1.0 {
					t.Fatalf("módulos: %v", d)
				}
			case "Configuración › Preferencias":
				if campo(d, "preferencias", "impresionFormato") != "TICKET_80MM" {
					t.Fatalf("preferencias: %v", d)
				}
			case "Configuración › Usuarios":
				items := lista(campo(d, "usuariosEmpresa", "items"))
				if campo(d, "usuariosEmpresa", "total") != 200.0 || len(items) != 20 || len(lista(d["establecimientos"])) != 46 ||
					len(lista(d["rolesAsignables"])) != 6 || len(lista(d["tiposDocumentoIdentidad"])) != 13 {
					t.Fatalf("usuarios: total %v, items %d, establecimientos %d, roles %d, tipos %d", campo(d, "usuariosEmpresa", "total"),
						len(items), len(lista(d["establecimientos"])), len(lista(d["rolesAsignables"])), len(lista(d["tiposDocumentoIdentidad"])))
				}
				// Apellido 001 (todos) y 002 (DNI y tres establecimientos).
				if campo(items[0], "todosEstablecimientos") != true || len(lista(campo(items[0], "establecimientos"))) != 0 ||
					campo(items[1], "tipoDocumento", "abreviatura") != "DNI" || len(lista(campo(items[1], "establecimientos"))) != 3 {
					t.Fatalf("usuarios: %v / %v", items[0], items[1])
				}
			}
		})
	}
}

// ORG-NF4/ORG-R1: el mismo documento con el token de cada empresa ve solo
// lo suyo; por id, lo ajeno es nulo (contraparte GraphQL del escenario 3 de
// T1, R193).
func TestGraphQL_DosTenants(t *testing.T) {
	s := nuevoSubgrafo(t)
	adminA, adminB := s.admin(testkit.TenantA), s.usuario(testkit.TenantB, "sub-b-001", "empresa-admin")
	dA := s.gql(t, adminA, `{ empresaActual { ruc } establecimientos { id } usuariosEmpresa { total } }`, nil)
	dB := s.gql(t, adminB, `{ empresaActual { ruc } establecimientos { id } usuariosEmpresa { total } }`, nil)
	if campo(dA, "empresaActual", "ruc") != "20100000001" || len(lista(dA["establecimientos"])) != 50 || campo(dA, "usuariosEmpresa", "total") != 200.0 {
		t.Fatalf("A: %v", dA)
	}
	if campo(dB, "empresaActual", "ruc") != "20100000002" || len(lista(dB["establecimientos"])) != 1 || campo(dB, "usuariosEmpresa", "total") != 1.0 {
		t.Fatalf("B: %v", dB)
	}
	// Entidades y usuario de A pedidos con el token de B: nulos.
	estA := campo(lista(dA["establecimientos"])[1], "id")
	d := s.gql(t, adminB, `query($r: [_Any!]!) { _entities(representations: $r) {
	  ... on Establecimiento { id } ... on Empresa { id } ... on UsuarioEmpresa { id } } usuarioEmpresa(id: "sub-a-002") { id } }`,
		map[string]any{"r": []any{
			map[string]any{"__typename": "Establecimiento", "id": estA},
			map[string]any{"__typename": "Empresa", "id": testkit.TenantA.String()},
			map[string]any{"__typename": "UsuarioEmpresa", "id": "sub-a-002"},
		}})
	if ents := lista(d["_entities"]); len(ents) != 3 || ents[0] != nil || ents[1] != nil || ents[2] != nil || d["usuarioEmpresa"] != nil {
		t.Fatalf("B ve datos de A: %v", d)
	}
	// Búsqueda con comodines literales: no coincide con todo.
	if d := s.gql(t, adminA, `{ usuariosEmpresa(buscar: "%") { total } }`, nil); campo(d, "usuariosEmpresa", "total") != 0.0 {
		t.Fatalf("buscar %%: %v", d)
	}
	if d := s.gql(t, adminA, `{ usuariosEmpresa(buscar: "apellido 01") { total items { apellidos } } }`, nil); campo(d, "usuariosEmpresa", "total") != 10.0 {
		t.Fatalf("buscar por apellido: %v", d)
	}
	if d := s.gql(t, adminA, `{ usuariosEmpresa(buscar: "00000042") { items { id } } }`, nil); campo(lista(campo(d, "usuariosEmpresa", "items"))[0], "id") != "sub-a-042" {
		t.Fatalf("buscar por documento: %v", d)
	}
}

// "Un vendedor no ve usuariosEmpresa" (T8, terminado cuando).
func TestGraphQL_VendedorNoVeUsuarios(t *testing.T) {
	s := nuevoSubgrafo(t)
	vend := s.usuario(testkit.TenantA, "sub-a-002", "vendedor")
	_, r := s.post(t, vend, `{ usuariosEmpresa { total items { email } } }`, nil)
	if r.codigo() != graphqlapi.CodigoProhibido || r.Data["usuariosEmpresa"] != nil {
		t.Fatalf("vendedor: %+v", r)
	}
	d := s.gql(t, vend, `{ misEstablecimientos { codigoSunat } empresaActual { ruc } }`, nil)
	if es := lista(d["misEstablecimientos"]); len(es) != 3 {
		t.Fatalf("misEstablecimientos de sub-a-002: %v", es)
	}
}

// Sin N+1: las sentencias SQL de una petición no dependen de cuántos ítems
// devuelve (DataLoader por nivel, GQL-R2).
func TestGraphQL_SinNMasUno(t *testing.T) {
	s := nuevoSubgrafo(t)
	owner := s.usuario(testkit.TenantA, "sub-a-001", "empresa-owner")
	usuarios := pantallas["Configuración › Usuarios"]
	pocos := s.sqlDe(t, owner, usuarios, map[string]any{"tamano": 2})
	muchos := s.sqlDe(t, owner, usuarios, map[string]any{"tamano": 100})
	t.Logf("Configuración › Usuarios: %d sentencias SQL con 2 usuarios, %d con 100", pocos, muchos)
	if pocos != muchos || muchos > 20 {
		t.Fatalf("N+1: %d sentencias con 2 usuarios, %d con 100", pocos, muchos)
	}
	est := pantallas["Configuración › Establecimientos"]
	n := s.sqlDe(t, owner, est, nil)
	t.Logf("Configuración › Establecimientos (50, con ubigeo): %d sentencias SQL", n)
	if n > 8 {
		t.Fatalf("establecimientos: %d sentencias", n)
	}
	// _entities: 3 o 50 establecimientos → mismas sentencias.
	d := s.gql(t, owner, `{ establecimientos { id } }`, nil)
	reps := func(k int) map[string]any {
		var r []any
		for _, e := range lista(d["establecimientos"])[:k] {
			r = append(r, map[string]any{"__typename": "Establecimiento", "id": campo(e, "id")})
		}
		return map[string]any{"r": r}
	}
	q := `query($r: [_Any!]!) { _entities(representations: $r) { ... on Establecimiento { nombre ubigeo { nombre } } } }`
	e3, e50 := s.sqlDe(t, owner, q, reps(3)), s.sqlDe(t, owner, q, reps(50))
	t.Logf("_entities: %d sentencias SQL con 3 establecimientos, %d con 50", e3, e50)
	if e3 != e50 {
		t.Fatalf("N+1 en _entities: %d con 3, %d con 50", e3, e50)
	}
}

// ORG-NF1: lecturas p95 < 50 ms con 50 establecimientos y 200 usuarios.
func TestGraphQL_P95(t *testing.T) {
	s := nuevoSubgrafo(t)
	owner := s.usuario(testkit.TenantA, "sub-a-001", "empresa-owner")
	const n = 200
	for nombre, consulta := range pantallas {
		vars := map[string]any{"tamano": 20}
		for range 10 { // calentamiento (conexiones, caché de consultas)
			s.gql(t, owner, consulta, vars)
		}
		dur := make([]time.Duration, 0, n)
		for i := range n {
			vars["pagina"] = i % 10
			ini := time.Now()
			s.gql(t, owner, consulta, vars)
			dur = append(dur, time.Since(ini))
		}
		slices.Sort(dur)
		p50, p95 := dur[n/2], dur[n*95/100]
		t.Logf("%-34s p50 %6.2f ms  p95 %6.2f ms", nombre, ms(p50), ms(p95))
		if p95 >= 50*time.Millisecond {
			t.Errorf("%s: p95 %v ≥ 50 ms (ORG-NF1)", nombre, p95)
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Kit de seguridad (02 T5) sobre /graphql: autenticación en HTTP; permiso
// por resolver (FORBIDDEN en errors[] → Prohibido); tenant cruzado sin datos.
func TestGraphQL_Seguridad(t *testing.T) {
	s := nuevoSubgrafo(t)
	llamar := func(consulta string) authkit.Llamada {
		return func(t *testing.T, token string) authkit.Resultado {
			t.Helper()
			rec, r := s.post(t, token, consulta, nil)
			switch {
			case rec.Code == http.StatusUnauthorized:
				return authkit.NoAutenticado
			case rec.Code == http.StatusForbidden, r.codigo() == graphqlapi.CodigoProhibido:
				return authkit.Prohibido
			case rec.Code >= 500, r.codigo() == graphqlapi.CodigoInterno:
				return authkit.ErrorServidor
			}
			return authkit.Aceptado
		}
	}
	casos := []struct {
		nombre, consulta string
		sinPermiso       authkit.Claims
		cruzado          func(t *testing.T, token string)
	}{
		{"empresaActual", `{ empresaActual { ruc } }`, nil, func(t *testing.T, token string) {
			if d := s.gql(t, token, `{ empresaActual { ruc } }`, nil); campo(d, "empresaActual", "ruc") != "20100000002" {
				t.Fatalf("token de B: %v", d)
			}
		}},
		{"usuariosEmpresa", `{ usuariosEmpresa { total } }`, s.idp.Usuario(testkit.TenantA, "vendedor"), func(t *testing.T, token string) {
			if d := s.gql(t, token, `{ usuariosEmpresa { total } usuarioEmpresa(id: "sub-a-002") { id } }`, nil); campo(d, "usuariosEmpresa", "total") != 1.0 || d["usuarioEmpresa"] != nil {
				t.Fatalf("token de B: %v", d)
			}
		}},
		{"rolesAsignables", `{ rolesAsignables { codigo } }`, s.idp.Usuario(testkit.TenantA, "cajero"), nil},
		{"departamentos", `{ departamentos { codigo } }`, nil, nil},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			authkit.Suite{
				IdP: s.idp, Llamar: llamar(c.consulta), Valido: s.idp.Usuario(testkit.TenantA, "empresa-owner"),
				SinPermiso: c.sinPermiso, TenantCruzado: c.cruzado,
			}.Ejecutar(t)
		})
	}
}
