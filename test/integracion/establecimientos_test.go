// Integración HTTP → aplicación → PostgreSQL (RLS) de empresa y
// establecimientos (03-organizacion T4, H-ORG-01 y H-ORG-03), con tokens del
// IdP falso de libs-go/auth/testkit (dos tenants), el kit de seguridad y la
// validación de los eventos del outbox contra los JSON Schema del contrato.
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/contratos"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// Tasa IGV 18 % sembrada en cada tenant.
func igvInicial(tid uuid.UUID) uuid.UUID {
	s := tid.String()
	return uuid.MustParse("0193a1c0-0000-7000-8000-3000000000" + s[len(s)-2:])
}

// Establecimiento 0000 de cada tenant sembrado (hereda el domicilio fiscal).
func principal(tid uuid.UUID) uuid.UUID {
	s := tid.String()
	return uuid.MustParse("0193a1c0-0000-7000-8000-2000000000" + s[len(s)-2:])
}

type api struct {
	entorno
	t         *testing.T
	idp       *authkit.IdP
	identidad *identidad.Memoria // IdentidadPort en memoria (keycloak_test.go usa el real)
	aut       func(http.Handler) http.Handler
	h         http.Handler
	relay     *pgxpool.Pool
	val       *contratos.Validador
}

// nuevaAPI levanta una BD migrada con las empresas A y B (cada una con su
// establecimiento 0000, la tasa IGV 18 % predeterminada desde 2020, los cinco
// módulos habilitados y las preferencias predeterminadas, como orgctl) y el
// handler HTTP real del servicio.
func nuevaAPI(t *testing.T) *api {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	a := &api{entorno: nuevoEntorno(t), t: t, idp: authkit.NuevoIdP(t), identidad: identidad.NuevaMemoria()}
	a.relay = testkit.Pool(t, a.bd.Relay)
	for i, tid := range []uuid.UUID{testkit.TenantA, testkit.TenantB} {
		a.exec(t, `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
		           VALUES ($1, $2, $3, 'Av. Luzuriaga 123', '020101', 'ACTIVA')`,
			tid, []string{"20100000001", "20100000002"}[i], "Empresa "+tid.String()[34:])
		a.exec(t, `INSERT INTO establecimientos (id, tenant_id, nombre, codigo, codigo_sunat, es_punto_venta,
		             es_almacen, direccion, ubigeo, hereda_domicilio_fiscal)
		           VALUES ($1, $2, 'Principal', 'P', '0000', true, true, 'Av. Luzuriaga 123', '020101', true)`,
			principal(tid), tid)
		a.exec(t, `INSERT INTO tasas_impuesto (id, tenant_id, codigo_tributo, nombre, porcentaje, vigente_desde, predeterminada)
		           VALUES ($1, $2, 'IGV', 'IGV 18 %', 18.00, '2020-01-01', true)`, igvInicial(tid), tid)
		a.exec(t, `INSERT INTO modulos_empresa (tenant_id, modulo, habilitado)
		           SELECT $1, m, true FROM unnest(ARRAY['INVENTARIO', 'CAJA', 'COMPRAS', 'PROMOCIONES', 'FACTURACION_ELECTRONICA']) m`, tid)
		a.exec(t, `INSERT INTO preferencias_empresa (tenant_id) VALUES ($1)`, tid)
	}
	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.aut = auth.HTTPMiddleware(v)
	a.montar(a.identidad)
	if a.val, err = contratos.NuevoValidador("../../contratos/eventos"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.verificarEventos)
	return a
}

// montar arma el handler real con el IdentidadPort dado (doble en memoria o
// el adaptador Keycloak de keycloak_test.go).
func (a *api) montar(idp aplicacion.IdentidadPort, opts ...aplicacion.Opcion) {
	a.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: a.aut,
		Idempotencia:  idem.Middleware(a.app, idem.Opciones{}),
		Organizacion:  aplicacion.NuevoServicio(pg.NuevoRepositorio(a.app), idp, opts...),
	}))
}

// exec como organizacion_plataforma (BYPASSRLS), como orgctl.
func (a *api) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := a.plat.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (a *api) admin(tid uuid.UUID) string {
	return a.idp.Firmar(a.idp.Usuario(tid, "empresa-admin").Con("sub", "sub-admin-"+tid.String()[34:]))
}

type resp struct {
	*httptest.ResponseRecorder
	t *testing.T
}

func (a *api) llamar(t *testing.T, metodo, ruta, token, cuerpo string, cab ...string) resp {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return resp{rec, t}
}

func (r resp) estado(want int) resp {
	r.t.Helper()
	if r.Code != want {
		r.t.Fatalf("estado %d, se esperaba %d: %s", r.Code, want, r.Body)
	}
	return r
}

func (r resp) json() map[string]any {
	r.t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &m); err != nil {
		r.t.Fatal(err)
	}
	return m
}

// errores exige 422 y devuelve errors[campo].
func (r resp) errores() map[string]any {
	r.t.Helper()
	m := r.estado(http.StatusUnprocessableEntity).json()
	errs, _ := m["errors"].(map[string]any)
	return errs
}

func cuerpoEst(nombre, codigo, sunat string, pv bool) string {
	b, _ := json.Marshal(map[string]any{
		"nombre": nombre, "codigo": codigo, "codigoSunat": sunat, "esPuntoVenta": pv, "esAlmacen": true,
		"direccion": "Jr. Simón Bolívar 450", "ubigeo": "020101",
	})
	return string(b)
}

func (a *api) crear(t *testing.T, tid uuid.UUID, cuerpo string) resp {
	t.Helper()
	return a.llamar(t, http.MethodPost, "/establecimientos", a.admin(tid), cuerpo, "Idempotency-Key", uuid.NewString())
}

func (a *api) crearOK(t *testing.T, tid uuid.UUID, nombre, codigo, sunat string, pv bool) string {
	t.Helper()
	return a.crear(t, tid, cuerpoEst(nombre, codigo, sunat, pv)).estado(http.StatusCreated).json()["id"].(string)
}

type estadoEst struct {
	nombre, direccion, ubigeo, codigoSunat string
	activo, puntoVenta                     bool
	version                                int
}

func (a *api) leerEst(t *testing.T, id string) (estadoEst, bool) {
	t.Helper()
	var e estadoEst
	err := a.plat.QueryRow(t.Context(), `SELECT nombre, direccion, ubigeo, codigo_sunat, activo, es_punto_venta, version
	                                       FROM establecimientos WHERE id = $1`, id).
		Scan(&e.nombre, &e.direccion, &e.ubigeo, &e.codigoSunat, &e.activo, &e.puntoVenta, &e.version)
	return e, err == nil
}

type eventoOutbox struct {
	tipo     string
	tenant   uuid.UUID
	agregado string
	version  float64
	data     map[string]any
}

// eventos devuelve el outbox en orden (rol relay).
func (a *api) eventos(t *testing.T) []eventoOutbox {
	t.Helper()
	filas, err := a.relay.Query(context.WithoutCancel(t.Context()),
		`SELECT tipo, tenant_id, payload FROM outbox ORDER BY creado_en, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer filas.Close()
	var out []eventoOutbox
	for filas.Next() {
		var e eventoOutbox
		var payload []byte
		if err := filas.Scan(&e.tipo, &e.tenant, &payload); err != nil {
			t.Fatal(err)
		}
		var sobre struct {
			Subject          string         `json:"subject"`
			AggregateVersion float64        `json:"aggregateversion"`
			Data             map[string]any `json:"data"`
		}
		if err := json.Unmarshal(payload, &sobre); err != nil {
			t.Fatal(err)
		}
		e.agregado, e.version, e.data = sobre.Subject, sobre.AggregateVersion, sobre.Data
		out = append(out, e)
	}
	if err := filas.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// verificarEventos: contrato de eventos. Cada evento del outbox valida
// contra su JSON Schema (contratos/eventos, copia verificada).
func (a *api) verificarEventos() {
	t := a.t
	filas, err := a.relay.Query(context.Background(), `SELECT tipo, payload FROM outbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer filas.Close()
	n := 0
	for filas.Next() {
		var tipo string
		var payload []byte
		if err := filas.Scan(&tipo, &payload); err != nil {
			t.Fatal(err)
		}
		if err := a.val.Validar(tipo, payload); err != nil {
			t.Errorf("evento %s no cumple su JSON Schema: %v\n%s", tipo, err, payload)
		}
		n++
	}
	t.Logf("contrato: %d eventos del outbox validados contra su JSON Schema", n)
}

// T1 escenarios 1 a 5 (caracterizacion/escenarios/organizacion): 1 y 2
// iguales al legado; 3, 4 y 5 corregidos.
func TestEstablecimientos_EscenariosLegado(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB

	// 1. Nombre o código repetido en la misma empresa → 422 (L3), sin distinguir mayúsculas.
	idA := a.crearOK(t, tA, "Almacén Norte", "A01", "0001", false)
	if errs := a.crear(t, tA, cuerpoEst("almacén norte", "B02", "0002", false)).errores(); errs["nombre"] == nil || len(errs) != 1 {
		t.Fatalf("nombre repetido: %v", errs)
	}
	if errs := a.crear(t, tA, cuerpoEst("Otro", "a01", "0002", false)).errores(); errs["codigo"] == nil || len(errs) != 1 {
		t.Fatalf("código repetido: %v", errs)
	}
	if errs := a.crear(t, tA, cuerpoEst("Otro", "B02", "0001", false)).errores(); errs["codigoSunat"] == nil {
		t.Fatalf("código SUNAT repetido: %v", errs)
	}

	// 2. El mismo nombre (y códigos) en otra empresa → aceptado.
	a.crearOK(t, tB, "Almacén Norte", "A01", "0001", false)

	// 3. Establecimiento de otra empresa → 404 (el legado lo devolvía: IDOR). No hay
	// GET REST (las lecturas van por GraphQL, T8): se prueban los comandos.
	tokB := a.admin(tB)
	a.llamar(t, http.MethodPut, "/establecimientos/"+idA, tokB, cuerpoEst("Robado", "R", "0009", false), "If-Match", `"1"`).
		estado(http.StatusNotFound)
	a.llamar(t, http.MethodPost, "/establecimientos/"+idA+"/desactivar", tokB, "").estado(http.StatusNotFound)
	a.llamar(t, http.MethodPost, "/establecimientos/"+idA+"/activar", tokB, "").estado(http.StatusNotFound)
	if e, _ := a.leerEst(t, idA); e.nombre != "Almacén Norte" || !e.activo || e.version != 1 {
		t.Fatalf("el tenant B modificó un establecimiento de A: %+v", e)
	}

	// 4. DELETE → 405: nada se borra (ORG-R3; el legado aceptaba borrar con stock).
	a.llamar(t, http.MethodDelete, "/establecimientos/"+idA, a.admin(tA), "").estado(http.StatusMethodNotAllowed)
	if _, ok := a.leerEst(t, idA); !ok {
		t.Fatal("el establecimiento se borró")
	}

	// 5. Mutación por GET → 405 (el legado desactivaba con GET /altabaja/{id}/0); se
	// desactiva con POST …/desactivar.
	a.llamar(t, http.MethodGet, "/establecimientos/"+idA+"/desactivar", a.admin(tA), "").estado(http.StatusMethodNotAllowed)
	if e, _ := a.leerEst(t, idA); !e.activo {
		t.Fatal("GET desactivó el establecimiento")
	}
	a.llamar(t, http.MethodPost, "/establecimientos/"+idA+"/desactivar", a.admin(tA), "").estado(http.StatusNoContent)
	if e, _ := a.leerEst(t, idA); e.activo || e.version != 2 {
		t.Fatalf("POST desactivar: %+v", e)
	}
}

// H-ORG-03: validaciones, ORG-R5, If-Match, eventos y auditoría.
func TestEstablecimientos_Reglas(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	tok := a.admin(tA)
	pA := principal(tA).String()

	t.Run("alta", func(t *testing.T) {
		r := a.crear(t, tA, cuerpoEst(" Tienda Centro ", "T1", "0003", true)).estado(http.StatusCreated)
		m := r.json()
		if m["nombre"] != "Tienda Centro" || m["activo"] != true || m["version"] != 1.0 || r.Header().Get("ETag") != `"1"` ||
			r.Header().Get("Location") != httpapi.Prefijo+"/establecimientos/"+m["id"].(string) {
			t.Fatalf("respuesta %v %v", m, r.Header())
		}
		if id := uuid.MustParse(m["id"].(string)); id.Version() != 7 {
			t.Fatalf("id no es UUIDv7: %s", id)
		}
	})
	t.Run("0000 reservado", func(t *testing.T) {
		errs := a.crear(t, tA, cuerpoEst("Otra sede", "S", "0000", true)).errores()
		if errs["codigoSunat"] == nil {
			t.Fatalf("%v", errs)
		}
	})
	t.Run("ubigeo inexistente y formato", func(t *testing.T) {
		errs := a.crear(t, tA, strings.Replace(cuerpoEst("X", "X", "0004", true), "020101", "999999", 1)).errores()
		if errs["ubigeo"] == nil {
			t.Fatalf("%v", errs)
		}
		errs = a.crear(t, tA, strings.Replace(cuerpoEst("X", "X", "00A4", true), `"esAlmacen":true`, `"esAlmacen":false`, 1)).errores()
		if errs["codigoSunat"] == nil {
			t.Fatalf("formato SUNAT: %v", errs)
		}
	})
	t.Run("sin función", func(t *testing.T) {
		errs := a.crear(t, tA, strings.Replace(cuerpoEst("X", "X", "0004", false), `"esAlmacen":true`, `"esAlmacen":false`, 1)).errores()
		if errs["esPuntoVenta"] == nil {
			t.Fatalf("%v", errs)
		}
	})
	t.Run("hereda solo el 0000", func(t *testing.T) {
		c := strings.Replace(cuerpoEst("X", "X", "0004", true), `"ubigeo":"020101"`, `"ubigeo":"020101","heredaDomicilioFiscal":true`, 1)
		if errs := a.crear(t, tA, c).errores(); errs["heredaDomicilioFiscal"] == nil {
			t.Fatalf("%v", errs)
		}
	})

	t.Run("modificar con If-Match y código SUNAT editable (R174)", func(t *testing.T) {
		id := a.crearOK(t, tA, "Almacén Sur", "AS", "0005", false)
		ruta := "/establecimientos/" + id
		a.llamar(t, http.MethodPut, ruta, tok, cuerpoEst("Almacén Sur", "AS", "0015", false)).estado(http.StatusBadRequest)
		r := a.llamar(t, http.MethodPut, ruta, tok, cuerpoEst("Almacén Sur", "AS", "0015", false), "If-Match", `"1"`).estado(http.StatusOK)
		if r.Header().Get("ETag") != `"2"` || r.json()["codigoSunat"] != "0015" {
			t.Fatalf("%v %s", r.Header(), r.Body)
		}
		a.llamar(t, http.MethodPut, ruta, tok, cuerpoEst("Almacén Sur 2", "AS", "0015", false), "If-Match", `"1"`).
			estado(http.StatusPreconditionFailed)
		if errs := a.llamar(t, http.MethodPut, ruta, tok, cuerpoEst("Principal", "AS", "0015", false), "If-Match", `"2"`).errores(); errs["nombre"] == nil {
			t.Fatalf("nombre de otro: %v", errs)
		}
		a.llamar(t, http.MethodPut, "/establecimientos/"+uuid.NewString(), tok, cuerpoEst("Z", "Z", "0099", false), "If-Match", `"1"`).
			estado(http.StatusNotFound)
	})

	t.Run("el 0000 no cambia de código y hereda el domicilio", func(t *testing.T) {
		ruta := "/establecimientos/" + pA
		if errs := a.llamar(t, http.MethodPut, ruta, tok, cuerpoEst("Principal", "P", "0001", true), "If-Match", `"1"`).errores(); errs["codigoSunat"] == nil {
			t.Fatalf("%v", errs)
		}
		c := strings.Replace(cuerpoEst("Sede Principal", "P", "0000", true), `"ubigeo":"020101"`, `"ubigeo":"150101","heredaDomicilioFiscal":true`, 1)
		m := a.llamar(t, http.MethodPut, ruta, tok, c, "If-Match", `"1"`).estado(http.StatusOK).json()
		if m["direccion"] != "Av. Luzuriaga 123" || m["ubigeo"] != "020101" || m["heredaDomicilioFiscal"] != true {
			t.Fatalf("hereda: %v", m)
		}
	})

	t.Run("último punto de venta (ORG-R5)", func(t *testing.T) {
		// A tiene el 0000 (PV) y "Tienda Centro" (PV). Se desactiva la tienda; luego el 0000 es el último.
		var tienda string
		if err := a.plat.QueryRow(t.Context(), `SELECT id FROM establecimientos WHERE tenant_id = $1 AND codigo = 'T1'`, tA).Scan(&tienda); err != nil {
			t.Fatal(err)
		}
		a.llamar(t, http.MethodPost, "/establecimientos/"+tienda+"/desactivar", tok, "").estado(http.StatusNoContent)
		antes := len(a.eventos(t))
		a.llamar(t, http.MethodPost, "/establecimientos/"+tienda+"/desactivar", tok, "").estado(http.StatusNoContent)
		if e, _ := a.leerEst(t, tienda); e.version != 2 || len(a.eventos(t)) != antes {
			t.Fatalf("desactivar dos veces no es idempotente: %+v", e)
		}
		if errs := a.llamar(t, http.MethodPost, "/establecimientos/"+pA+"/desactivar", tok, "").errores(); errs["activo"] == nil {
			t.Fatalf("desactivar el último PV: %v", errs)
		}
		c := strings.Replace(cuerpoEst("Sede Principal", "P", "0000", false), `"ubigeo":"020101"`, `"ubigeo":"020101","heredaDomicilioFiscal":true`, 1)
		if errs := a.llamar(t, http.MethodPut, "/establecimientos/"+pA, tok, c, "If-Match", `"2"`).errores(); errs["esPuntoVenta"] == nil {
			t.Fatalf("quitar la función al último PV: %v", errs)
		}
		// Reactivada la tienda, el 0000 ya se puede desactivar (R172: la Sede Principal puede quedar inactiva).
		a.llamar(t, http.MethodPost, "/establecimientos/"+tienda+"/activar", tok, "").estado(http.StatusNoContent)
		a.llamar(t, http.MethodPost, "/establecimientos/"+pA+"/desactivar", tok, "").estado(http.StatusNoContent)
	})

	t.Run("eventos y auditoría", func(t *testing.T) {
		evs := a.eventos(t)
		ultimo := evs[len(evs)-1]
		if ultimo.tipo != aplicacion.TipoEstablecimientoActualizado || ultimo.tenant != tA || ultimo.agregado != pA ||
			ultimo.data["activo"] != false || ultimo.version != ultimo.data["version"] {
			t.Fatalf("último evento %+v", ultimo)
		}
		var acciones []string
		filas, err := a.plat.Query(t.Context(), `SELECT accion || ':' || actor FROM auditoria_configuracion
		                                          WHERE tenant_id = $1 AND entidad_id = $2 ORDER BY creado_en`, tA, pA)
		if err != nil {
			t.Fatal(err)
		}
		defer filas.Close()
		for filas.Next() {
			var s string
			_ = filas.Scan(&s)
			acciones = append(acciones, s)
		}
		if strings.Join(acciones, ",") != "MODIFICAR:sub-admin-0a,DESACTIVAR:sub-admin-0a" {
			t.Fatalf("auditoría del 0000: %v", acciones)
		}
	})
}

// ORG-R5 bajo concurrencia: dos desactivaciones simultáneas de los dos
// únicos puntos de venta no dejan a la empresa sin ninguno (bloqueo de la
// fila de la empresa).
func TestEstablecimientos_UltimoPuntoVentaConcurrente(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	otro := a.crearOK(t, tA, "Tienda", "T", "0001", true)
	tok := a.admin(tA)
	var wg sync.WaitGroup
	codigos := make([]int, 2)
	for i, id := range []string{principal(tA).String(), otro} {
		wg.Go(func() {
			codigos[i] = a.llamar(t, http.MethodPost, "/establecimientos/"+id+"/desactivar", tok, "").Code
		})
	}
	wg.Wait()
	var activos int
	if err := a.plat.QueryRow(t.Context(), `SELECT count(*) FROM establecimientos WHERE tenant_id = $1 AND activo AND es_punto_venta`, tA).
		Scan(&activos); err != nil {
		t.Fatal(err)
	}
	if activos != 1 || codigos[0]+codigos[1] != http.StatusNoContent+http.StatusUnprocessableEntity {
		t.Fatalf("puntos de venta activos %d, respuestas %v", activos, codigos)
	}
}

// Idempotency-Key en el alta (libs-go/idem): el reintento repite la
// respuesta sin crear otro establecimiento.
func TestEstablecimientos_Idempotencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	clave := uuid.NewString()
	c := cuerpoEst("Almacén", "A", "0001", false)
	r1 := a.llamar(t, http.MethodPost, "/establecimientos", a.admin(tA), c, "Idempotency-Key", clave).estado(http.StatusCreated)
	r2 := a.llamar(t, http.MethodPost, "/establecimientos", a.admin(tA), c, "Idempotency-Key", clave).estado(http.StatusCreated)
	if r1.Body.String() != r2.Body.String() || r2.Header().Get(idem.CabeceraRepetida) != "true" {
		t.Fatalf("respuesta repetida distinta: %s / %s", r1.Body, r2.Body)
	}
	var n int
	if err := a.plat.QueryRow(t.Context(), `SELECT count(*) FROM establecimientos WHERE tenant_id = $1`, tA).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("establecimientos %d, se esperaba 2 (0000 + 1)", n)
	}
	a.llamar(t, http.MethodPost, "/establecimientos", a.admin(tA), c).estado(http.StatusBadRequest)
	// La misma clave con otro cuerpo: libs-go/idem responde 422 (borrador IETF).
	a.llamar(t, http.MethodPost, "/establecimientos", a.admin(tA), cuerpoEst("Otro", "O", "0002", false), "Idempotency-Key", clave).
		estado(http.StatusUnprocessableEntity)
}

// Segunda barrera de L3: si la verificación previa no lo detecta, el índice
// único de la BD rechaza el duplicado y el adaptador lo traduce al campo.
func TestEstablecimientos_IndiceUnicoComoSegundaBarrera(t *testing.T) {
	a := nuevaAPI(t)
	repo := pg.NuevoRepositorio(a.app)
	ctx := tenant.With(t.Context(), testkit.TenantA)
	for campo, e := range map[string]dominio.Establecimiento{
		"nombre":      {Nombre: "PRINCIPAL", Codigo: "Z1", CodigoSunat: "0101"},
		"codigo":      {Nombre: "Z2", Codigo: "p", CodigoSunat: "0102"},
		"codigoSunat": {Nombre: "Z3", Codigo: "Z3", CodigoSunat: "0000"},
	} {
		e.ID, e.EsAlmacen, e.Direccion, e.Ubigeo, e.Activo, e.Version = uuid.New(), true, "D", "020101", true, 1
		err := repo.EnTx(ctx, func(tx aplicacion.Tx) error { return tx.InsertarEstablecimiento(ctx, e, "prueba") })
		var val *dominio.ErrValidacion
		if !errors.As(err, &val) || val.Campos[campo] == nil {
			t.Errorf("%s: %v", campo, err)
		}
	}
}

const empresaCuerpo = `{"razonSocial":"Comercial Andina S.A.C.","nombreComercial":"Andina","direccionFiscal":"Jr. Nuevo 5",
  "ubigeo":"150101","telefono":"043421000","email":"contacto@andina.pe"}`

// H-ORG-01: PUT /empresa, RUC inmutable, tenant del token, If-Match y
// sincronización del domicilio fiscal (ORG-R6).
func TestEmpresa_Modificar(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	tok := a.admin(tA)

	if errs := a.llamar(t, http.MethodPut, "/empresa", tok, strings.Replace(empresaCuerpo, "{", `{"ruc":"20999999999",`, 1), "If-Match", `"1"`).
		errores(); errs["ruc"] == nil {
		t.Fatalf("RUC: %v", errs)
	}
	// Tenant en el cuerpo (kit de seguridad): rechazado; nunca se usa para elegir empresa.
	for _, campo := range []string{"tenantId", "empresaId", "id"} {
		c := strings.Replace(empresaCuerpo, "{", `{"`+campo+`":"`+tB.String()+`",`, 1)
		if errs := a.llamar(t, http.MethodPut, "/empresa", tok, c, "If-Match", `"1"`).errores(); errs[campo] == nil {
			t.Fatalf("%s en el cuerpo: %v", campo, errs)
		}
	}
	if errs := a.llamar(t, http.MethodPut, "/empresa", tok, strings.Replace(empresaCuerpo, "150101", "999999", 1), "If-Match", `"1"`).
		errores(); errs["ubigeo"] == nil {
		t.Fatalf("ubigeo: %v", errs)
	}
	a.llamar(t, http.MethodPut, "/empresa", tok, empresaCuerpo, "If-Match", `"7"`).estado(http.StatusPreconditionFailed)
	a.llamar(t, http.MethodPut, "/empresa", tok, empresaCuerpo).estado(http.StatusBadRequest)

	r := a.llamar(t, http.MethodPut, "/empresa", tok, empresaCuerpo, "If-Match", `"1"`).estado(http.StatusOK)
	m := r.json()
	if r.Header().Get("ETag") != `"2"` || m["id"] != tA.String() || m["ruc"] != "20100000001" || m["razonSocial"] != "Comercial Andina S.A.C." ||
		m["email"] != "contacto@andina.pe" || m["version"] != 2.0 {
		t.Fatalf("respuesta %v %v", r.Header(), m)
	}

	// ORG-R6: el 0000 que hereda toma la nueva dirección y ubigeo.
	if e, _ := a.leerEst(t, principal(tA).String()); e.direccion != "Jr. Nuevo 5" || e.ubigeo != "150101" || e.version != 2 {
		t.Fatalf("0000 de A: %+v", e)
	}
	// La empresa y el 0000 de B no cambian.
	var razonB string
	if err := a.plat.QueryRow(t.Context(), `SELECT razon_social FROM empresas WHERE id = $1`, tB).Scan(&razonB); err != nil || razonB != "Empresa 0b" {
		t.Fatalf("empresa B: %q %v", razonB, err)
	}
	if e, _ := a.leerEst(t, principal(tB).String()); e.direccion != "Av. Luzuriaga 123" || e.version != 1 {
		t.Fatalf("0000 de B: %+v", e)
	}

	evs := a.eventos(t)
	if len(evs) != 2 || evs[0].tipo != aplicacion.TipoEmpresaActualizada || evs[0].agregado != tA.String() || evs[0].version != 2 ||
		evs[1].tipo != aplicacion.TipoEstablecimientoActualizado || evs[1].agregado != principal(tA).String() ||
		evs[1].data["direccion"] != "Jr. Nuevo 5" {
		t.Fatalf("eventos %+v", evs)
	}
	var auditoria int
	if err := a.plat.QueryRow(t.Context(), `SELECT count(*) FROM auditoria_configuracion
	                                         WHERE tenant_id = $1 AND actor = 'sub-admin-0a' AND antes IS NOT NULL AND despues IS NOT NULL`, tA).
		Scan(&auditoria); err != nil || auditoria != 2 {
		t.Fatalf("auditoría %d %v", auditoria, err)
	}

	// Mismo domicilio: no se toca el 0000.
	a.llamar(t, http.MethodPut, "/empresa", tok, strings.Replace(empresaCuerpo, "Andina\"", "Andina 2\"", 1), "If-Match", `"2"`).estado(http.StatusOK)
	if len(a.eventos(t)) != 3 {
		t.Fatal("sin cambio de domicilio no debe publicarse EstablecimientoActualizado")
	}
}

// Kit de seguridad (02 T5, ADR-019) en cada endpoint: token inválido,
// sin empresa, permiso faltante (vendedor) y tenant cruzado.
func TestSeguridad_Endpoints(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	idA := a.crearOK(t, tA, "Almacén", "A", "0001", false)

	cruzado := func(metodo, ruta, cuerpo string) func(t *testing.T, token string) {
		return func(t *testing.T, token string) {
			antes, _ := a.leerEst(t, idA)
			r := a.llamar(t, metodo, ruta, token, cuerpo, "If-Match", `"1"`)
			if r.Code != http.StatusNotFound {
				t.Fatalf("token de B sobre %s: %d, se esperaba 404", ruta, r.Code)
			}
			if despues, _ := a.leerEst(t, idA); despues != antes {
				t.Fatalf("el tenant B modificó el establecimiento de A: %+v → %+v", antes, despues)
			}
		}
	}
	casos := []struct {
		metodo, ruta string
		cruzado      func(t *testing.T, token string)
	}{
		{http.MethodPut, "/empresa", func(t *testing.T, token string) {
			// Con el token de B, PUT /empresa solo puede tocar la empresa B.
			a.llamar(t, http.MethodPut, "/empresa", token, empresaCuerpo, "If-Match", `"1"`).estado(http.StatusOK)
			var razon string
			_ = a.plat.QueryRow(t.Context(), `SELECT razon_social FROM empresas WHERE id = $1`, tA).Scan(&razon)
			if razon != "Empresa 0a" {
				t.Fatalf("el tenant B modificó la empresa A: %q", razon)
			}
		}},
		{http.MethodPost, "/establecimientos", nil},
		{http.MethodPut, "/establecimientos/" + idA, cruzado(http.MethodPut, "/establecimientos/"+idA, cuerpoEst("X", "X", "0009", false))},
		{http.MethodPost, "/establecimientos/" + idA + "/activar", nil},
		{http.MethodPost, "/establecimientos/" + idA + "/desactivar", cruzado(http.MethodPost, "/establecimientos/"+idA+"/desactivar", "")},
	}
	for _, c := range casos {
		t.Run(c.metodo+" "+c.ruta, func(t *testing.T) {
			authkit.Suite{
				IdP:           a.idp,
				Llamar:        authkit.LlamadaHTTP(a.h, c.metodo, httpapi.Prefijo+c.ruta),
				Valido:        a.idp.Usuario(tA, "empresa-owner"),
				SinPermiso:    a.idp.Usuario(tA, "vendedor"),
				TenantCruzado: c.cruzado,
			}.Ejecutar(t)
		})
	}
}
