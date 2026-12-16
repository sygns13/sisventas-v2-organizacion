// Integración HTTP → aplicación → PostgreSQL (RLS) de tasas de impuesto,
// módulos y preferencias (03-organizacion T5, H-ORG-04 a H-ORG-06): reglas de
// vigencia con la restricción EXCLUDE como segunda barrera, versión por tenant
// (R191), recálculo de mfa_requerido entre empresas (R54) y contrato de los 3
// eventos (verificarEventos de nuevaAPI).
package integracion_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// dia: fecha de negocio de hoy (Lima) + n días, AAAA-MM-DD.
func dia(n int) string {
	return dominio.HoyLima(time.Now()).AddDate(0, 0, n).Format(dominio.FormatoFecha)
}

func cuerpoTasa(nombre, porcentaje string, pred bool, desde string, hasta *string) string {
	b, _ := json.Marshal(map[string]any{
		"codigoTributo": "IGV", "nombre": nombre, "porcentaje": porcentaje, "vigenteDesde": desde,
		"vigenteHasta": hasta, "predeterminada": pred,
	})
	return string(b)
}

func (a *api) registrarTasa(t *testing.T, tid uuid.UUID, cuerpo string) resp {
	t.Helper()
	return a.llamar(t, http.MethodPost, "/tasas-impuesto", a.admin(tid), cuerpo, "Idempotency-Key", uuid.NewString())
}

func (a *api) versiones(t *testing.T, tid uuid.UUID) (tasas, modulos int) {
	t.Helper()
	if err := a.plat.QueryRow(t.Context(), `SELECT version_tasas, version_modulos FROM empresas WHERE id = $1`, tid).
		Scan(&tasas, &modulos); err != nil {
		t.Fatal(err)
	}
	return tasas, modulos
}

func (a *api) eventosDe(t *testing.T, tipo string) []eventoOutbox {
	t.Helper()
	var out []eventoOutbox
	for _, e := range a.eventos(t) {
		if e.tipo == tipo {
			out = append(out, e)
		}
	}
	return out
}

func (a *api) auditoria(t *testing.T, tid uuid.UUID, entidad string) []string {
	t.Helper()
	filas, err := a.plat.Query(t.Context(), `SELECT accion FROM auditoria_configuracion
	                                          WHERE tenant_id = $1 AND entidad = $2 AND despues IS NOT NULL ORDER BY creado_en, id`, tid, entidad)
	if err != nil {
		t.Fatal(err)
	}
	acciones, err := pgx.CollectRows(filas, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return acciones
}

// T1 escenario 7 (caracterizacion/escenarios/organizacion/config-igv-fuera-de-rango):
// el legado respondía 422 a igv_peru = 150 por PUT /configs/modificar-list. v2:
// POST /tasas-impuesto con 150 → 422 con errors.porcentaje (igual al legado en el
// resultado; ahora es una tasa por tenant con vigencia, no una fila global).
func TestTasas_EscenarioLegadoIGV150(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	for _, p := range []string{`"150.00"`, `"150"`, `150`} {
		c := strings.Replace(cuerpoTasa("IGV 150", "X", false, dia(10), nil), `"X"`, p, 1)
		if errs := a.registrarTasa(t, tA, c).errores(); errs["porcentaje"] == nil || len(errs) != 1 {
			t.Fatalf("porcentaje %s: %v", p, errs)
		}
	}
	if v, _ := a.versiones(t, tA); v != 1 || len(a.eventos(t)) != 0 {
		t.Fatal("un rechazo no debe cambiar la versión ni publicar")
	}
}

// H-ORG-04: alta, solapes, predeterminada única, inmutabilidad de la vigente,
// cierre, evento con todas las tasas y auditoría.
func TestTasas_Reglas(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	tok := a.admin(tA)
	igvA := igvInicial(tA).String()

	// 10,5 % (régimen especial) como tasa adicional no predeterminada.
	r := a.registrarTasa(t, tA, cuerpoTasa(" IGV 10,5 % (régimen especial) ", "10.50", false, dia(-30), new(dia(15)))).
		estado(http.StatusCreated)
	especial := r.json()
	if especial["nombre"] != "IGV 10,5 % (régimen especial)" || especial["porcentaje"] != "10.50" || especial["version"] != 1.0 ||
		r.Header().Get("ETag") != `"1"` || r.Header().Get("Location") != httpapi.Prefijo+"/tasas-impuesto/"+especial["id"].(string) {
		t.Fatalf("alta: %v %v", especial, r.Header())
	}

	// Superponer dos tasas IGV con el mismo nombre → 422 con el campo.
	if errs := a.registrarTasa(t, tA, cuerpoTasa("IGV 18 %", "18.00", false, dia(100), nil)).errores(); errs["vigenteDesde"] == nil || len(errs) != 1 {
		t.Fatalf("solape: %v", errs)
	}
	// Otra predeterminada del mismo tributo en esas fechas → 422.
	if errs := a.registrarTasa(t, tA, cuerpoTasa("IGV 15 %", "15.00", true, dia(100), nil)).errores(); errs["predeterminada"] == nil {
		t.Fatalf("predeterminada: %v", errs)
	}
	// El mismo nombre en el tenant B no choca con A.
	a.registrarTasa(t, tB, cuerpoTasa("IGV 10,5 % (régimen especial)", "10.50", false, dia(-30), new(dia(15)))).estado(http.StatusCreated)

	// ORG-R4: la tasa vigente no se modifica; solo se cierra.
	if errs := a.llamar(t, http.MethodPut, "/tasas-impuesto/"+igvA, tok, cuerpoTasa("IGV 18 %", "19.00", true, "2020-01-01", nil), "If-Match", `"1"`).
		errores(); errs["vigenteDesde"] == nil {
		t.Fatalf("modificar vigente: %v", errs)
	}
	ruta := "/tasas-impuesto/" + igvA + "/cerrar-vigencia"
	if errs := a.llamar(t, http.MethodPost, ruta, tok, `{"vigenteHasta":"`+dia(-1)+`"}`, "If-Match", `"1"`).errores(); errs["vigenteHasta"] == nil {
		t.Fatalf("cerrar antes de hoy: %v", errs)
	}
	a.llamar(t, http.MethodPost, ruta, tok, `{"vigenteHasta":"`+dia(59)+`"}`, "If-Match", `"7"`).estado(http.StatusPreconditionFailed)
	r = a.llamar(t, http.MethodPost, ruta, tok, `{"vigenteHasta":"`+dia(59)+`"}`, "If-Match", `"1"`).estado(http.StatusOK)
	if m := r.json(); m["vigenteHasta"] != dia(59) || m["version"] != 2.0 || r.Header().Get("ETag") != `"2"` {
		t.Fatalf("cerrar: %v", m)
	}

	// Una tasa futura sí se modifica (If-Match) y luego pasa a ser la predeterminada contigua.
	futura := a.registrarTasa(t, tA, cuerpoTasa("IGV 15 %", "15.00", false, dia(60), nil)).estado(http.StatusCreated).json()["id"].(string)
	rf := "/tasas-impuesto/" + futura
	a.llamar(t, http.MethodPut, rf, tok, cuerpoTasa("IGV 15 %", "12.00", true, dia(60), nil)).estado(http.StatusBadRequest)
	m := a.llamar(t, http.MethodPut, rf, tok, cuerpoTasa("IGV 15 %", "12.00", true, dia(60), nil), "If-Match", `"1"`).estado(http.StatusOK).json()
	if m["porcentaje"] != "12.00" || m["predeterminada"] != true || m["version"] != 2.0 {
		t.Fatalf("modificar futura: %v", m)
	}
	a.llamar(t, http.MethodPut, rf, tok, cuerpoTasa("IGV 15 %", "15.00", true, dia(60), nil), "If-Match", `"1"`).estado(http.StatusPreconditionFailed)
	// Alargar la IGV 18 % ahora choca con la nueva predeterminada → vigenteHasta.
	if errs := a.llamar(t, http.MethodPost, ruta, tok, `{"vigenteHasta":"`+dia(60)+`"}`, "If-Match", `"2"`).errores(); errs["vigenteHasta"] == nil {
		t.Fatalf("alargar: %v", errs)
	}

	// IDOR: el tenant B no ve las tasas de A.
	tokB := a.admin(tB)
	a.llamar(t, http.MethodPut, rf, tokB, cuerpoTasa("Robada", "1.00", false, dia(90), nil), "If-Match", `"2"`).estado(http.StatusNotFound)
	a.llamar(t, http.MethodPost, rf+"/cerrar-vigencia", tokB, `{"vigenteHasta":"`+dia(90)+`"}`, "If-Match", `"2"`).estado(http.StatusNotFound)
	a.llamar(t, http.MethodPut, "/tasas-impuesto/"+uuid.NewString(), tok, cuerpoTasa("X", "1.00", false, dia(90), nil), "If-Match", `"1"`).
		estado(http.StatusNotFound)

	// Versión por tenant (R191) y evento con estado completo.
	if v, _ := a.versiones(t, tA); v != 5 { // alta, cierre, alta, modificación
		t.Fatalf("version_tasas de A = %d, se esperaba 5", v)
	}
	if v, _ := a.versiones(t, tB); v != 2 {
		t.Fatalf("version_tasas de B = %d, se esperaba 2", v)
	}
	var evsA []eventoOutbox
	for _, e := range a.eventosDe(t, aplicacion.TipoTasasImpuestoActualizadas) {
		if e.tenant == tA {
			evsA = append(evsA, e)
		}
	}
	if len(evsA) != 4 {
		t.Fatalf("eventos de A: %d", len(evsA))
	}
	ultimo := evsA[3]
	tasas, _ := ultimo.data["tasas"].([]any)
	if ultimo.agregado != tA.String() || ultimo.version != 5 || len(tasas) != 3 {
		t.Fatalf("último evento: %+v", ultimo)
	}
	if got := a.auditoria(t, tA, aplicacion.EntidadTasaImpuesto); strings.Join(got, ",") != "CREAR,CERRAR_VIGENCIA,CREAR,MODIFICAR" {
		t.Fatalf("auditoría: %v", got)
	}
}

// Segunda barrera: si la validación previa no lo detecta, la restricción
// EXCLUDE de la BD rechaza el solape y el adaptador lo traduce.
func TestTasas_ExcludeComoSegundaBarrera(t *testing.T) {
	a := nuevaAPI(t)
	repo := pg.NuevoRepositorio(a.app)
	ctx := tenant.With(t.Context(), testkit.TenantA)
	for want, tasa := range map[error]dominio.TasaImpuesto{
		dominio.ErrSolapeVigencia:          {Nombre: "IGV 18 %", Predeterminada: false},
		dominio.ErrPredeterminadaDuplicada: {Nombre: "IGV 15 %", Predeterminada: true},
	} {
		tasa.ID, tasa.CodigoTributo, tasa.Porcentaje, tasa.VigenteDesde, tasa.Version = uuid.New(), "IGV", 1500, dominio.Fecha(2030, 1, 1), 1
		err := repo.EnTx(ctx, func(tx aplicacion.Tx) error { return tx.InsertarTasa(ctx, tasa, "prueba") })
		if !errors.Is(err, want) {
			t.Errorf("insertar %s: %v, se esperaba %v", tasa.Nombre, err, want)
		}
	}
	// También al modificar (GuardarTasa) una existente.
	err := repo.EnTx(ctx, func(tx aplicacion.Tx) error {
		ok := dominio.TasaImpuesto{ID: uuid.New(), CodigoTributo: "IGV", Nombre: "IGV 15 %", Porcentaje: 1500,
			VigenteDesde: dominio.Fecha(2030, 1, 1), Version: 1}
		if err := tx.InsertarTasa(ctx, ok, "prueba"); err != nil {
			return err
		}
		ok.Predeterminada = true
		return tx.GuardarTasa(ctx, ok)
	})
	if !errors.Is(err, dominio.ErrPredeterminadaDuplicada) {
		t.Fatalf("guardar: %v", err)
	}
	// Lectura: porcentaje y fechas tal cual (numeric(5,2), date).
	_ = repo.EnTx(ctx, func(tx aplicacion.Tx) error {
		ts, err := tx.Tasas(ctx)
		if err != nil || len(ts) != 1 || ts[0].Porcentaje != 1800 || !ts[0].VigenteDesde.Equal(dominio.Fecha(2020, 1, 1)) || ts[0].VigenteHasta != nil {
			t.Errorf("tasas: %v %+v", err, ts)
		}
		return nil
	})
}

// Idempotency-Key en el alta de tasas.
func TestTasas_Idempotencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	clave := uuid.NewString()
	c := cuerpoTasa("ISC", "10.00", false, dia(5), nil)
	r1 := a.llamar(t, http.MethodPost, "/tasas-impuesto", a.admin(tA), c, "Idempotency-Key", clave).estado(http.StatusCreated)
	r2 := a.llamar(t, http.MethodPost, "/tasas-impuesto", a.admin(tA), c, "Idempotency-Key", clave).estado(http.StatusCreated)
	if r1.Body.String() != r2.Body.String() {
		t.Fatal("respuesta repetida distinta")
	}
	if v, _ := a.versiones(t, tA); v != 2 {
		t.Fatalf("version_tasas %d: el reintento no debe registrar otra", v)
	}
	a.llamar(t, http.MethodPost, "/tasas-impuesto", a.admin(tA), c).estado(http.StatusBadRequest)
}

const todosModulos = `{"inventario":true,"caja":true,"compras":true,"promociones":true,"facturacionElectronica":true}`

// H-ORG-05 (ADR-014): estado completo, If-Match por tenant, requiereAjusteInicial.
func TestModulos(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	tok := a.admin(tA)
	sinInv := strings.Replace(todosModulos, `"inventario":true`, `"inventario":false`, 1)

	a.llamar(t, http.MethodPut, "/modulos", tok, sinInv).estado(http.StatusBadRequest)
	a.llamar(t, http.MethodPut, "/modulos", tok, sinInv, "If-Match", `"2"`).estado(http.StatusPreconditionFailed)
	// Sin cambio: 200 con la misma versión, sin evento.
	if r := a.llamar(t, http.MethodPut, "/modulos", tok, todosModulos, "If-Match", `"1"`).estado(http.StatusOK); r.Header().Get("ETag") != `"1"` {
		t.Fatalf("sin cambio: %v", r.Header())
	}
	r := a.llamar(t, http.MethodPut, "/modulos", tok, sinInv, "If-Match", `"1"`).estado(http.StatusOK)
	if m := r.json(); m["inventario"] != false || m["caja"] != true || m["version"] != 2.0 || r.Header().Get("ETag") != `"2"` {
		t.Fatalf("apagar inventario: %v", m)
	}
	a.llamar(t, http.MethodPut, "/modulos", tok, todosModulos, "If-Match", `"2"`).estado(http.StatusOK)

	var habilitado bool
	if err := a.plat.QueryRow(t.Context(), `SELECT habilitado FROM modulos_empresa WHERE tenant_id = $1 AND modulo = 'INVENTARIO'`, tA).
		Scan(&habilitado); err != nil || !habilitado {
		t.Fatalf("INVENTARIO de A: %v %v", habilitado, err)
	}
	evs := a.eventosDe(t, aplicacion.TipoModulosEmpresaActualizados)
	if len(evs) != 2 || evs[0].data["requiereAjusteInicial"] != false || evs[1].data["requiereAjusteInicial"] != true ||
		evs[1].version != 3 || evs[1].agregado != tA.String() {
		t.Fatalf("eventos %+v", evs)
	}
	if _, v := a.versiones(t, tA); v != 3 {
		t.Fatalf("version_modulos de A = %d", v)
	}
	// B no cambió.
	if _, v := a.versiones(t, tB); v != 1 {
		t.Fatalf("version_modulos de B = %d", v)
	}
	if got := a.auditoria(t, tA, aplicacion.EntidadModulos); len(got) != 2 {
		t.Fatalf("auditoría: %v", got)
	}
	// Un módulo inexistente (p. ej. restaurantes, DIFERIDO) → 422.
	if errs := a.llamar(t, http.MethodPut, "/modulos", tok, strings.Replace(todosModulos, "{", `{"restaurantes":true,`, 1), "If-Match", `"3"`).
		errores(); errs["restaurantes"] == nil {
		t.Fatalf("%v", errs)
	}
}

const prefsBase = `{"impresionCopias":1,"impresionVistaPrevia":true,"impresionFormato":"TICKET_80MM","mfaObligatorioAdmins":true,"monedaPredeterminada":"PEN"}`

// H-ORG-06: validación por tipo, If-Match, evento y recálculo de mfa_requerido
// de los owner/admin con la regla entre empresas (R48, R54), con la función
// SECURITY DEFINER (00003) leyendo otro tenant bajo RLS.
func TestPreferencias(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	tok := a.admin(tA)
	usuario := func(id string, tid uuid.UUID, estado string, roles ...string) {
		a.exec(t, `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, estado)
		           VALUES ($1, $2, $1 || '@empresa.pe', 'Ana', 'Pérez', $3, $4)`, id, tid, roles, estado)
	}
	usuario("owner-a", tA, "ACTIVO", "empresa-owner")
	usuario("admin-ab", tA, "INVITADO", "empresa-admin")
	usuario("admin-ab", tB, "ACTIVO", "empresa-admin") // admin también en B (MFA activo)
	usuario("vendedor-a", tA, "ACTIVO", "vendedor")
	usuario("fallido-a", tA, "FALLIDO", "empresa-admin") // no existe en el IdP

	for nombre, c := range map[string]struct{ viejo, nuevo, campo string }{
		"copias fuera de rango": {`"impresionCopias":1`, `"impresionCopias":6`, "impresionCopias"},
		"formato desconocido":   {`"TICKET_80MM"`, `"A5"`, "impresionFormato"},
		"moneda no admitida":    {`"PEN"`, `"USD"`, "monedaPredeterminada"},
	} {
		t.Run(nombre, func(t *testing.T) {
			if errs := a.llamar(t, http.MethodPut, "/preferencias", tok, strings.Replace(prefsBase, c.viejo, c.nuevo, 1), "If-Match", `"1"`).
				errores(); errs[c.campo] == nil {
				t.Fatalf("%v", errs)
			}
		})
	}
	a.llamar(t, http.MethodPut, "/preferencias", tok, prefsBase, "If-Match", `"3"`).estado(http.StatusPreconditionFailed)

	// Copias: cambia la versión; sin MFA no se llama al IdP.
	r := a.llamar(t, http.MethodPut, "/preferencias", tok, strings.Replace(prefsBase, `"impresionCopias":1`, `"impresionCopias":2`, 1), "If-Match", `"1"`).
		estado(http.StatusOK)
	if m := r.json(); m["impresionCopias"] != 2.0 || m["version"] != 2.0 || r.Header().Get("ETag") != `"2"` || a.identidad.Llamadas() != 0 {
		t.Fatalf("copias: %v (IdP %d)", m, a.identidad.Llamadas())
	}

	// IdP caído al apagar el MFA → 503 y nada guardado.
	sinMfa := strings.Replace(strings.Replace(prefsBase, `"impresionCopias":1`, `"impresionCopias":2`, 1), `"mfaObligatorioAdmins":true`, `"mfaObligatorioAdmins":false`, 1)
	a.identidad.Fallo = errors.New("keycloak caído")
	a.llamar(t, http.MethodPut, "/preferencias", tok, sinMfa, "If-Match", `"2"`).estado(http.StatusServiceUnavailable)
	var mfa bool
	var version int
	if err := a.plat.QueryRow(t.Context(), `SELECT mfa_obligatorio_admins, version FROM preferencias_empresa WHERE tenant_id = $1`, tA).
		Scan(&mfa, &version); err != nil || !mfa || version != 2 {
		t.Fatalf("tras el 503: mfa=%v version=%d %v", mfa, version, err)
	}
	if n := len(a.eventosDe(t, aplicacion.TipoConfiguracionActualizada)); n != 1 {
		t.Fatalf("tras el 503: %d eventos de configuración", n)
	}
	a.identidad.Fallo = nil

	// Apagar el MFA de A: owner-a → false; admin-ab sigue true (admin en B con MFA, R54).
	a.llamar(t, http.MethodPut, "/preferencias", tok, sinMfa, "If-Match", `"2"`).estado(http.StatusOK)
	for u, want := range map[string]bool{"owner-a": false, "admin-ab": true} {
		if v, ok := a.identidad.MfaRequerido(u); !ok || v != want {
			t.Errorf("%s: mfa_requerido=%v (fijado %v), se esperaba %v", u, v, ok, want)
		}
	}
	for _, u := range []string{"vendedor-a", "fallido-a"} {
		if _, ok := a.identidad.MfaRequerido(u); ok {
			t.Errorf("%s no debió tocarse", u)
		}
	}
	if v, ok := a.identidad.MfaOrganizacion(tA); !ok || v {
		t.Fatalf("atributo de la organización A: %v %v", v, ok)
	}

	// B apaga el MFA: admin-ab ya no es admin en ninguna empresa con MFA.
	a.llamar(t, http.MethodPut, "/preferencias", a.admin(tB),
		strings.Replace(prefsBase, `"mfaObligatorioAdmins":true`, `"mfaObligatorioAdmins":false`, 1), "If-Match", `"1"`).estado(http.StatusOK)
	if v, _ := a.identidad.MfaRequerido("admin-ab"); v {
		t.Fatal("admin-ab: mfa_requerido debió quedar en false")
	}
	// A lo vuelve a encender: owner-a y admin-ab → true.
	conMfa := strings.Replace(prefsBase, `"impresionCopias":1`, `"impresionCopias":2`, 1)
	a.llamar(t, http.MethodPut, "/preferencias", tok, conMfa, "If-Match", `"3"`).estado(http.StatusOK)
	for _, u := range []string{"owner-a", "admin-ab"} {
		if v, _ := a.identidad.MfaRequerido(u); !v {
			t.Errorf("%s: mfa_requerido debió quedar en true", u)
		}
	}

	evs := a.eventosDe(t, aplicacion.TipoConfiguracionActualizada)
	if len(evs) != 4 || evs[1].data["mfaObligatorioAdmins"] != false || evs[1].version != 3 || evs[1].agregado != tA.String() {
		t.Fatalf("eventos %+v", evs)
	}
	if got := a.auditoria(t, tA, aplicacion.EntidadPreferencias); len(got) != 3 {
		t.Fatalf("auditoría: %v", got)
	}
}

// Kit de seguridad (02 T5, ADR-019) en los endpoints de T5: token inválido,
// sin empresa, permiso faltante (vendedor) y tenant cruzado.
func TestSeguridad_EndpointsConfiguracion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	igvA := igvInicial(tA).String()
	futura := a.registrarTasa(t, tA, cuerpoTasa("IGV 15 %", "15.00", false, dia(60), nil)).estado(http.StatusCreated).json()["id"].(string)

	tasaSinCambio := func(id string) func(t *testing.T, token string) {
		return func(t *testing.T, token string) {
			var antes, despues int
			_ = a.plat.QueryRow(t.Context(), `SELECT version FROM tasas_impuesto WHERE id = $1`, id).Scan(&antes)
			ruta := "/tasas-impuesto/" + id
			a.llamar(t, http.MethodPut, ruta, token, cuerpoTasa("X", "1.00", false, dia(90), nil), "If-Match", `"1"`).estado(http.StatusNotFound)
			a.llamar(t, http.MethodPost, ruta+"/cerrar-vigencia", token, `{"vigenteHasta":"`+dia(90)+`"}`, "If-Match", `"1"`).estado(http.StatusNotFound)
			_ = a.plat.QueryRow(t.Context(), `SELECT version FROM tasas_impuesto WHERE id = $1`, id).Scan(&despues)
			if antes != despues {
				t.Fatalf("el tenant B modificó una tasa de A")
			}
		}
	}
	// Con el token de B, /modulos y /preferencias solo tocan la empresa B.
	soloPropio := func(metodo, ruta, cuerpo string) func(t *testing.T, token string) {
		return func(t *testing.T, token string) {
			a.llamar(t, metodo, ruta, token, cuerpo, "If-Match", `"1"`).estado(http.StatusOK)
			if tasas, modulos := a.versiones(t, tA); tasas != 2 || modulos != 1 {
				t.Fatalf("versiones de A cambiaron: %d %d", tasas, modulos)
			}
			var v int
			_ = a.plat.QueryRow(t.Context(), `SELECT version FROM preferencias_empresa WHERE tenant_id = $1`, tA).Scan(&v)
			if v != 1 {
				t.Fatalf("preferencias de A cambiaron: %d", v)
			}
		}
	}
	casos := []struct {
		metodo, ruta string
		cruzado      func(t *testing.T, token string)
	}{
		{http.MethodPost, "/tasas-impuesto", nil},
		{http.MethodPut, "/tasas-impuesto/" + futura, tasaSinCambio(futura)},
		{http.MethodPost, "/tasas-impuesto/" + igvA + "/cerrar-vigencia", tasaSinCambio(igvA)},
		{http.MethodPut, "/modulos", soloPropio(http.MethodPut, "/modulos", strings.Replace(todosModulos, `"caja":true`, `"caja":false`, 1))},
		{http.MethodPut, "/preferencias", soloPropio(http.MethodPut, "/preferencias", strings.Replace(prefsBase, `"impresionCopias":1`, `"impresionCopias":3`, 1))},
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
