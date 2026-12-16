package httpapi_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

const tasaOK = `{"codigoTributo":"IGV","nombre":"IGV 18 %","porcentaje":"18.00","vigenteDesde":"2027-01-01",
  "vigenteHasta":null,"predeterminada":true}`

func cuerpo(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRegistrarTasa_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPost, "/tasas-impuesto", p.admin(), tasaOK, nil)
	if rec.Code != http.StatusCreated || rec.Header().Get("ETag") != `"1"` ||
		rec.Header().Get("Location") != httpapi.Prefijo+"/tasas-impuesto/01938f00-0000-7000-8000-0000000b0003" {
		t.Fatalf("estado %d, cabeceras %v: %s", rec.Code, rec.Header(), rec.Body)
	}
	m := cuerpo(t, rec.Body.Bytes())
	if m["porcentaje"] != "18.00" || m["vigenteDesde"] != "2027-01-01" || m["vigenteHasta"] != nil || m["predeterminada"] != true {
		t.Fatalf("cuerpo %v", m)
	}
	if _, ok := m["vigenteHasta"]; !ok {
		t.Fatal("vigenteHasta va como null")
	}
	if p.idem != 1 || p.org.tenant != testkit.TenantA || !p.org.tasa.VigenteDesde.Equal(dominio.Fecha(2027, 1, 1)) ||
		p.org.tasa.VigenteHasta != nil || p.org.tasa.Porcentaje != "18.00" {
		t.Fatalf("idem=%d datos %+v", p.idem, p.org.tasa)
	}
	con := strings.Replace(tasaOK, `"vigenteHasta":null`, `"vigenteHasta":"2027-12-31"`, 1)
	rec = p.llamar(t, http.MethodPost, "/tasas-impuesto", p.admin(), con, nil)
	if rec.Code != http.StatusCreated || cuerpo(t, rec.Body.Bytes())["vigenteHasta"] != "2027-12-31" {
		t.Fatalf("con fin: %d %s", rec.Code, rec.Body)
	}
}

func TestRegistrarTasa_PeticionInvalida(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.admin()
	for nombre, c := range map[string]struct {
		cuerpo string
		campos []string
	}{
		"faltan obligatorios":   {`{"vigenteHasta":null}`, []string{"codigoTributo", "nombre", "porcentaje", "vigenteDesde", "predeterminada"}},
		"porcentaje numérico":   {strings.Replace(tasaOK, `"18.00"`, `150`, 1), []string{"porcentaje"}},
		"fecha inválida":        {strings.Replace(tasaOK, `"2027-01-01"`, `"01/01/2027"`, 1), []string{"vigenteDesde"}},
		"fin inválido":          {strings.Replace(tasaOK, `"vigenteHasta":null`, `"vigenteHasta":"2027-02-30"`, 1), []string{"vigenteHasta"}},
		"tenant en el cuerpo":   {strings.Replace(tasaOK, `{`, `{"tenantId":"`+testkit.TenantB.String()+`",`, 1), []string{"tenantId"}},
		"predeterminada string": {strings.Replace(tasaOK, `"predeterminada":true`, `"predeterminada":"si"`, 1), []string{"predeterminada"}},
	} {
		t.Run(nombre, func(t *testing.T) {
			errs := errores(t, p.llamar(t, http.MethodPost, "/tasas-impuesto", tok, c.cuerpo, nil))
			if len(errs) != len(c.campos) {
				t.Fatalf("%v", errs)
			}
			for _, campo := range c.campos {
				if errs[campo] == nil {
					t.Fatalf("falta %s: %v", campo, errs)
				}
			}
		})
	}
	if p.org.llamadas != 0 {
		t.Fatal("una petición inválida no debe llegar al caso de uso")
	}
	// T1 escenario 7 (IGV 150 → 422): el dominio lo rechaza; el 422 llega con el campo.
	p.org.err = dominio.Validacion("porcentaje", "Debe ser mayor que 0 y menor que 100, con 2 decimales.")
	if errs := errores(t, p.llamar(t, http.MethodPost, "/tasas-impuesto", tok, strings.Replace(tasaOK, `"18.00"`, `"150.00"`, 1), nil)); errs["porcentaje"] == nil {
		t.Fatalf("%v", errs)
	}
}

func TestModificarTasa_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.New()
	rec := p.llamar(t, http.MethodPut, "/tasas-impuesto/"+id.String(), p.admin(), tasaOK, map[string]string{"If-Match": `"2"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"3"` || p.org.id != id || p.org.version != 2 {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
	for nombre, c := range map[string]struct {
		ruta, cuerpo string
		cab          map[string]string
		want         int
	}{
		"id inválido":  {"/tasas-impuesto/x", tasaOK, map[string]string{"If-Match": `"1"`}, http.StatusNotFound},
		"sin If-Match": {"/tasas-impuesto/" + id.String(), tasaOK, nil, http.StatusBadRequest},
		"JSON roto":    {"/tasas-impuesto/" + id.String(), `{`, map[string]string{"If-Match": `"1"`}, http.StatusBadRequest},
		"incompleto":   {"/tasas-impuesto/" + id.String(), `{}`, map[string]string{"If-Match": `"1"`}, http.StatusUnprocessableEntity},
	} {
		t.Run(nombre, func(t *testing.T) {
			if rec := p.llamar(t, http.MethodPut, c.ruta, p.admin(), c.cuerpo, c.cab); rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d", rec.Code, c.want)
			}
		})
	}
	if p.org.llamadas != 1 {
		t.Fatalf("llamadas %d", p.org.llamadas)
	}
}

func TestCerrarVigencia_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.New()
	ruta := "/tasas-impuesto/" + id.String() + "/cerrar-vigencia"
	v1 := map[string]string{"If-Match": `"1"`}
	rec := p.llamar(t, http.MethodPost, ruta, p.admin(), `{"vigenteHasta":"2026-12-31"}`, v1)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"2"` || !p.org.hasta.Equal(dominio.Fecha(2026, 12, 31)) ||
		cuerpo(t, rec.Body.Bytes())["vigenteHasta"] != "2026-12-31" {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
	if errs := errores(t, p.llamar(t, http.MethodPost, ruta, p.admin(), `{}`, v1)); errs["vigenteHasta"] == nil {
		t.Fatalf("obligatorio: %v", errs)
	}
	if errs := errores(t, p.llamar(t, http.MethodPost, ruta, p.admin(), `{"vigenteHasta":"31-12-2026"}`, v1)); errs["vigenteHasta"] == nil {
		t.Fatalf("formato: %v", errs)
	}
	if errs := errores(t, p.llamar(t, http.MethodPost, ruta, p.admin(), `{"vigenteHasta":"2026-12-31","porcentaje":"1.00"}`, v1)); errs["porcentaje"] == nil {
		t.Fatalf("campo extra: %v", errs)
	}
	for _, c := range []struct {
		ruta, cuerpo string
		cab          map[string]string
		want         int
	}{
		{"/tasas-impuesto/x/cerrar-vigencia", `{"vigenteHasta":"2026-12-31"}`, v1, http.StatusNotFound},
		{ruta, `{"vigenteHasta":"2026-12-31"}`, nil, http.StatusBadRequest},
		{ruta, `{`, v1, http.StatusBadRequest},
	} {
		if rec := p.llamar(t, http.MethodPost, c.ruta, p.admin(), c.cuerpo, c.cab); rec.Code != c.want {
			t.Errorf("%s %s: estado %d, se esperaba %d", c.ruta, c.cuerpo, rec.Code, c.want)
		}
	}
	if p.org.llamadas != 1 {
		t.Fatalf("llamadas %d", p.org.llamadas)
	}
}

const modulosOK = `{"inventario":true,"caja":false,"compras":true,"promociones":true,"facturacionElectronica":true}`

func TestModificarModulos_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPut, "/modulos", p.admin(), modulosOK, map[string]string{"If-Match": `"1"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
	m := cuerpo(t, rec.Body.Bytes())
	if m["caja"] != false || m["inventario"] != true || m["version"] != 2.0 || len(m) != 6 {
		t.Fatalf("cuerpo %v", m)
	}
	if p.org.modulos != (dominio.EstadoModulos{Inventario: true, Compras: true, Promociones: true, FacturacionElectronica: true}) {
		t.Fatalf("estado %+v", p.org.modulos)
	}
	if errs := errores(t, p.llamar(t, http.MethodPut, "/modulos", p.admin(), `{"caja":true}`, map[string]string{"If-Match": `"1"`})); len(errs) != 4 {
		t.Fatalf("estado completo: %v", errs)
	}
	if errs := errores(t, p.llamar(t, http.MethodPut, "/modulos", p.admin(), strings.Replace(modulosOK, "{", `{"restaurantes":true,`, 1),
		map[string]string{"If-Match": `"1"`})); errs["restaurantes"] == nil {
		t.Fatalf("módulo desconocido: %v", errs)
	}
	if rec := p.llamar(t, http.MethodPut, "/modulos", p.admin(), modulosOK, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("sin If-Match: %d", rec.Code)
	}
	if rec := p.llamar(t, http.MethodPut, "/modulos", p.admin(), `[`, map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusBadRequest {
		t.Fatalf("JSON roto: %d", rec.Code)
	}
	p.org.err = dominio.ErrVersion
	if rec := p.llamar(t, http.MethodPut, "/modulos", p.admin(), modulosOK, map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("412: %d", rec.Code)
	}
}

const preferenciasOK = `{"impresionCopias":2,"impresionVistaPrevia":true,"impresionFormato":"TICKET_80MM",
  "mfaObligatorioAdmins":false,"monedaPredeterminada":"PEN"}`

func TestModificarPreferencias_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	v1 := map[string]string{"If-Match": `"1"`}
	rec := p.llamar(t, http.MethodPut, "/preferencias", p.admin(), preferenciasOK, v1)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
	if m := cuerpo(t, rec.Body.Bytes()); m["impresionCopias"] != 2.0 || m["mfaObligatorioAdmins"] != false || m["version"] != 2.0 {
		t.Fatalf("cuerpo %v", m)
	}
	if p.org.prefs.ImpresionFormato != "TICKET_80MM" || p.org.prefs.MfaObligatorioAdmins {
		t.Fatalf("datos %+v", p.org.prefs)
	}
	if errs := errores(t, p.llamar(t, http.MethodPut, "/preferencias", p.admin(), `{}`, v1)); len(errs) != 5 {
		t.Fatalf("obligatorios: %v", errs)
	}
	if errs := errores(t, p.llamar(t, http.MethodPut, "/preferencias", p.admin(), strings.Replace(preferenciasOK, "2,", "2.5,", 1), v1)); errs["impresionCopias"] == nil {
		t.Fatalf("tipo: %v", errs)
	}
	// Claves que no se migran (impresoras, url_consulta_cpe): campo no permitido.
	if errs := errores(t, p.llamar(t, http.MethodPut, "/preferencias", p.admin(), strings.Replace(preferenciasOK, "{", `{"impresoraVentas":"EPSON",`, 1), v1)); errs["impresoraVentas"] == nil {
		t.Fatalf("clave no migrada: %v", errs)
	}
	if rec := p.llamar(t, http.MethodPut, "/preferencias", p.admin(), preferenciasOK, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("sin If-Match: %d", rec.Code)
	}
	if rec := p.llamar(t, http.MethodPut, "/preferencias", p.admin(), `{`, v1); rec.Code != http.StatusBadRequest {
		t.Fatalf("JSON roto: %d", rec.Code)
	}
}

// IdP caído (ErrIdentidad) → 503 RFC 9457 con Retry-After, sin exponer la causa.
func TestPreferencias_IdPNoDisponible(t *testing.T) {
	p := nuevaPrueba(t)
	p.org.err = errors.Join(aplicacion.ErrIdentidad, errors.New("keycloak: connection refused"))
	rec := p.llamar(t, http.MethodPut, "/preferencias", p.admin(), preferenciasOK, map[string]string{"If-Match": `"1"`})
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("estado %d %v", rec.Code, rec.Header())
	}
	if strings.Contains(rec.Body.String(), "keycloak") {
		t.Fatal("el 503 no debe exponer la causa")
	}
}

// Sin DELETE ni GET de tasas (las lecturas van por GraphQL, T8): 405.
func TestRutas_TasasSinBorrado(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.NewString()
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodDelete, "/tasas-impuesto/" + id},
		{http.MethodGet, "/tasas-impuesto/" + id},
		{http.MethodGet, "/tasas-impuesto"},
		{http.MethodGet, "/modulos"},
		{http.MethodPost, "/preferencias"},
	} {
		if rec := p.llamar(t, c.metodo, c.ruta, p.admin(), "", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: estado %d, se esperaba 405", c.metodo, c.ruta, rec.Code)
		}
	}
	if p.org.llamadas != 0 {
		t.Fatal("no debió llegar a los casos de uso")
	}
}
