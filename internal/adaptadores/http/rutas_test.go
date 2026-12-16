package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// falso registra la última llamada y devuelve err (o un resultado fijo).
type falso struct {
	err      error
	actor    string
	tenant   uuid.UUID
	version  int
	id       uuid.UUID
	activo   *bool
	cambio   dominio.CambioEmpresa
	datos    dominio.DatosEstablecimiento
	tasa     dominio.DatosTasa
	hasta    time.Time
	modulos  dominio.EstadoModulos
	prefs    dominio.DatosPreferencias
	llamadas int

	// usuarios (usuarios_test.go)
	actorU  aplicacion.Actor
	idU     string
	nuevo   dominio.UsuarioNuevo
	datosU  dominio.DatosUsuario
	accion  string
	yaEnIdP bool
}

func (f *falso) registrar(ctx context.Context, actor string) {
	f.llamadas++
	f.actor = actor
	f.tenant, _ = tenant.From(ctx)
}

func (f *falso) ModificarEmpresa(ctx context.Context, actor string, version int, c dominio.CambioEmpresa) (dominio.Empresa, error) {
	f.registrar(ctx, actor)
	f.version, f.cambio = version, c
	return dominio.Empresa{ID: f.tenant, RUC: "20123456789", RazonSocial: c.RazonSocial, DireccionFiscal: c.DireccionFiscal,
		Ubigeo: c.Ubigeo, Estado: dominio.EmpresaActiva, Version: version + 1}, f.err
}

func (f *falso) CrearEstablecimiento(ctx context.Context, actor string, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error) {
	f.registrar(ctx, actor)
	f.datos = d
	return dominio.Establecimiento{ID: uuid.MustParse("01938f00-0000-7000-8000-0000000a0001"), Nombre: d.Nombre,
		Codigo: d.Codigo, CodigoSunat: d.CodigoSunat, EsAlmacen: d.EsAlmacen, Direccion: d.Direccion, Ubigeo: d.Ubigeo,
		Activo: true, Version: 1}, f.err
}

func (f *falso) ModificarEstablecimiento(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error) {
	f.registrar(ctx, actor)
	f.id, f.version, f.datos = id, version, d
	return dominio.Establecimiento{ID: id, Nombre: d.Nombre, Version: version + 1}, f.err
}

func (f *falso) CambiarEstadoEstablecimiento(ctx context.Context, actor string, id uuid.UUID, activo bool) error {
	f.registrar(ctx, actor)
	f.id, f.activo = id, &activo
	return f.err
}

func (f *falso) RegistrarTasa(ctx context.Context, actor string, d dominio.DatosTasa) (dominio.TasaImpuesto, error) {
	f.registrar(ctx, actor)
	f.tasa = d
	p, _ := dominio.ParsePorcentaje(d.Porcentaje)
	return dominio.TasaImpuesto{ID: uuid.MustParse("01938f00-0000-7000-8000-0000000b0003"), CodigoTributo: d.CodigoTributo,
		Nombre: d.Nombre, Porcentaje: p, VigenteDesde: d.VigenteDesde, VigenteHasta: d.VigenteHasta,
		Predeterminada: d.Predeterminada, Version: 1}, f.err
}

func (f *falso) ModificarTasa(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosTasa) (dominio.TasaImpuesto, error) {
	f.registrar(ctx, actor)
	f.id, f.version, f.tasa = id, version, d
	return dominio.TasaImpuesto{ID: id, VigenteDesde: d.VigenteDesde, Porcentaje: 1800, Version: version + 1}, f.err
}

func (f *falso) CerrarVigenciaTasa(ctx context.Context, actor string, id uuid.UUID, version int, hasta time.Time) (dominio.TasaImpuesto, error) {
	f.registrar(ctx, actor)
	f.id, f.version, f.hasta = id, version, hasta
	return dominio.TasaImpuesto{ID: id, VigenteDesde: dominio.Fecha(2020, 1, 1), VigenteHasta: &hasta, Porcentaje: 1800,
		Version: version + 1}, f.err
}

func (f *falso) ModificarModulos(ctx context.Context, actor string, version int, e dominio.EstadoModulos) (dominio.Modulos, error) {
	f.registrar(ctx, actor)
	f.version, f.modulos = version, e
	return dominio.Modulos{EstadoModulos: e, Version: version + 1}, f.err
}

func (f *falso) ModificarPreferencias(ctx context.Context, actor string, version int, d dominio.DatosPreferencias) (dominio.Preferencias, error) {
	f.registrar(ctx, actor)
	f.version, f.prefs = version, d
	return dominio.Preferencias{DatosPreferencias: d, Version: version + 1}, f.err
}

type prueba struct {
	idp  *authkit.IdP
	h    http.Handler
	org  *falso
	idem int // peticiones que pasaron por el middleware de idempotencia
}

func nuevaPrueba(t *testing.T) *prueba {
	t.Helper()
	p := &prueba{idp: authkit.NuevoIdP(t), org: &falso{}}
	cfg := p.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(v),
		Idempotencia: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.idem++; next.ServeHTTP(w, r) })
		},
		Organizacion: p.org,
	}))
	return p
}

func (p *prueba) admin() string { return p.idp.Firmar(p.idp.Usuario(testkit.TenantA, "empresa-admin")) }

func (p *prueba) llamar(t *testing.T, metodo, ruta, token, cuerpo string, cab map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	return rec
}

func errores(t *testing.T, rec *httptest.ResponseRecorder) map[string][]string {
	t.Helper()
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("estado %d, se esperaba 422: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("Content-Type %q", ct)
	}
	var cuerpo struct {
		Errors map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cuerpo); err != nil {
		t.Fatal(err)
	}
	return cuerpo.Errors
}

const empresaOK = `{"razonSocial":"Andina SAC","direccionFiscal":"Av. 1","ubigeo":"020101","email":null}`

// Todo lo que cuelga de /api/organizacion exige JWT válido y empresa activa,
// incluso las rutas inexistentes.
func TestRutas_AutenticacionAntesQueNada(t *testing.T) {
	p := nuevaPrueba(t)
	for nombre, c := range map[string]struct {
		token, ruta string
		want        int
	}{
		"sin token":            {"", "/nada", http.StatusUnauthorized},
		"clave no publicada":   {p.idp.FirmarNoPublicada(p.idp.Usuario(testkit.TenantA, "vendedor")), "/nada", http.StatusUnauthorized},
		"platform-admin":       {p.idp.Firmar(p.idp.Plataforma()), "/nada", http.StatusForbidden},
		"ruta inexistente":     {p.admin(), "/nada", http.StatusNotFound},
		"sin token, ruta real": {"", "/empresa", http.StatusUnauthorized},
	} {
		t.Run(nombre, func(t *testing.T) {
			if rec := p.llamar(t, http.MethodGet, c.ruta, c.token, "", nil); rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d: %s", rec.Code, c.want, rec.Body)
			}
		})
	}
	if p.org.llamadas != 0 {
		t.Fatal("ninguna petición debió llegar a los casos de uso")
	}
}

func TestRutas_OpcionesObligatorias(t *testing.T) {
	nop := func(h http.Handler) http.Handler { return h }
	for nombre, opt := range map[string]httpapi.Opciones{
		"sin autenticación": {Idempotencia: nop, Organizacion: &falso{}},
		"sin idempotencia":  {Autenticacion: nop, Organizacion: &falso{}},
		"sin casos de uso":  {Autenticacion: nop, Idempotencia: nop},
	} {
		t.Run(nombre, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("se esperaba pánico")
				}
			}()
			httpapi.Rutas(opt)
		})
	}
}

// Permiso organizacion:configurar (requirements §5.1): un vendedor → 403.
func TestRutas_PermisoConfigurar(t *testing.T) {
	p := nuevaPrueba(t)
	vendedor := p.idp.Firmar(p.idp.Usuario(testkit.TenantA, "vendedor"))
	id := uuid.NewString()
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodPut, "/empresa"},
		{http.MethodPost, "/establecimientos"},
		{http.MethodPut, "/establecimientos/" + id},
		{http.MethodPost, "/establecimientos/" + id + "/activar"},
		{http.MethodPost, "/establecimientos/" + id + "/desactivar"},
		{http.MethodPost, "/tasas-impuesto"},
		{http.MethodPut, "/tasas-impuesto/" + id},
		{http.MethodPost, "/tasas-impuesto/" + id + "/cerrar-vigencia"},
		{http.MethodPut, "/modulos"},
		{http.MethodPut, "/preferencias"},
	} {
		if rec := p.llamar(t, c.metodo, c.ruta, vendedor, empresaOK, map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: estado %d, se esperaba 403", c.metodo, c.ruta, rec.Code)
		}
	}
	if p.org.llamadas != 0 || p.idem != 0 {
		t.Fatal("un 403 no debe llegar a los casos de uso ni consumir la clave de idempotencia")
	}
}

func TestModificarEmpresa_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPut, "/empresa", p.admin(), empresaOK, map[string]string{"If-Match": `"3"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"4"` {
		t.Fatalf("estado %d, ETag %q: %s", rec.Code, rec.Header().Get("ETag"), rec.Body)
	}
	var emp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &emp); err != nil {
		t.Fatal(err)
	}
	if emp["ruc"] != "20123456789" || emp["version"] != 4.0 || emp["id"] != testkit.TenantA.String() {
		t.Fatalf("cuerpo %v", emp)
	}
	if _, ok := emp["email"]; !ok {
		t.Fatal("los opcionales van como null")
	}
	if p.org.version != 3 || p.org.tenant != testkit.TenantA || p.org.actor == "" || p.org.cambio.Email != nil {
		t.Fatalf("llamada %+v", p.org)
	}
}

func TestModificarEmpresa_PeticionInvalida(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.admin()
	v1 := map[string]string{"If-Match": `"1"`}

	for nombre, c := range map[string]struct {
		cuerpo string
		cab    map[string]string
		want   int
	}{
		"sin If-Match":          {empresaOK, nil, http.StatusBadRequest},
		"If-Match sin comillas": {empresaOK, map[string]string{"If-Match": "1"}, http.StatusBadRequest},
		"If-Match débil":        {empresaOK, map[string]string{"If-Match": `W/"1"`}, http.StatusBadRequest},
		"If-Match cero":         {empresaOK, map[string]string{"If-Match": `"0"`}, http.StatusBadRequest},
		"JSON roto":             {`{"razonSocial":`, v1, http.StatusBadRequest},
		"dos objetos":           {empresaOK + `{}`, v1, http.StatusBadRequest},
		"basura al final":       {empresaOK + `x`, v1, http.StatusBadRequest},
		"cuerpo enorme":         {`{"razonSocial":"` + strings.Repeat("a", 70<<10) + `"}`, v1, http.StatusRequestEntityTooLarge},
	} {
		t.Run(nombre, func(t *testing.T) {
			if rec := p.llamar(t, http.MethodPut, "/empresa", tok, c.cuerpo, c.cab); rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d: %s", rec.Code, c.want, rec.Body)
			}
		})
	}

	// H-ORG-01: el RUC no se cambia por la API → 422 con el campo.
	errs := errores(t, p.llamar(t, http.MethodPut, "/empresa", tok, `{"ruc":"20999999999","razonSocial":"X","direccionFiscal":"D","ubigeo":"020101"}`, v1))
	if len(errs["ruc"]) != 1 || !strings.Contains(errs["ruc"][0], "RUC") {
		t.Fatalf("ruc: %v", errs)
	}
	// ORG-R1: el tenant en el cuerpo no se acepta.
	for _, campo := range []string{"tenantId", "empresaId", "id"} {
		errs = errores(t, p.llamar(t, http.MethodPut, "/empresa", tok, `{"`+campo+`":"`+testkit.TenantB.String()+`"}`, v1))
		if errs[campo] == nil {
			t.Fatalf("%s: %v", campo, errs)
		}
	}
	errs = errores(t, p.llamar(t, http.MethodPut, "/empresa", tok, `{"telefono":"9"}`, v1))
	if len(errs) != 3 || errs["razonSocial"] == nil || errs["direccionFiscal"] == nil || errs["ubigeo"] == nil {
		t.Fatalf("obligatorios: %v", errs)
	}
	errs = errores(t, p.llamar(t, http.MethodPut, "/empresa", tok, `{"razonSocial":5}`, v1))
	if errs["razonSocial"] == nil {
		t.Fatalf("tipo: %v", errs)
	}
	if p.org.llamadas != 0 {
		t.Fatal("una petición inválida no debe llegar al caso de uso")
	}
}

// Traducción de errores de dominio a RFC 9457.
func TestErroresDeDominio(t *testing.T) {
	for nombre, c := range map[string]struct {
		err  error
		want int
	}{
		"validación":    {dominio.Validacion("ubigeo", "No existe."), http.StatusUnprocessableEntity},
		"no encontrado": {dominio.ErrNoEncontrado, http.StatusNotFound},
		"versión":       {dominio.ErrVersion, http.StatusPreconditionFailed},
		"otro":          {errors.New("bd caída"), http.StatusInternalServerError},
	} {
		t.Run(nombre, func(t *testing.T) {
			p := nuevaPrueba(t)
			p.org.err = c.err
			rec := p.llamar(t, http.MethodPut, "/empresa", p.admin(), empresaOK, map[string]string{"If-Match": `"1"`})
			if rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d", rec.Code, c.want)
			}
			if strings.Contains(rec.Body.String(), "bd caída") {
				t.Fatal("un 500 no debe exponer la causa")
			}
		})
	}
}

const establecimientoOK = `{"nombre":"Almacén Norte","codigo":"A01","codigoSunat":"0001","esPuntoVenta":false,
  "esAlmacen":true,"direccion":"Jr. Simón Bolívar 450","ubigeo":"020101"}`

func TestCrearEstablecimiento_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPost, "/establecimientos", p.admin(), establecimientoOK, nil)
	if rec.Code != http.StatusCreated || rec.Header().Get("ETag") != `"1"` ||
		rec.Header().Get("Location") != httpapi.Prefijo+"/establecimientos/01938f00-0000-7000-8000-0000000a0001" {
		t.Fatalf("estado %d, cabeceras %v: %s", rec.Code, rec.Header(), rec.Body)
	}
	if p.idem != 1 || p.org.datos.Nombre != "Almacén Norte" || p.org.datos.HeredaDomicilioFiscal {
		t.Fatalf("idem=%d datos %+v", p.idem, p.org.datos)
	}
	errs := errores(t, p.llamar(t, http.MethodPost, "/establecimientos", p.admin(), `{"nombre":"X"}`, nil))
	if len(errs) != 6 {
		t.Fatalf("obligatorios: %v", errs)
	}
	errs = errores(t, p.llamar(t, http.MethodPost, "/establecimientos", p.admin(),
		strings.Replace(establecimientoOK, `"esAlmacen":true`, `"esAlmacen":"si"`, 1), nil))
	if errs["esAlmacen"] == nil {
		t.Fatalf("tipo: %v", errs)
	}
	errs = errores(t, p.llamar(t, http.MethodPost, "/establecimientos", p.admin(),
		strings.Replace(establecimientoOK, `{`, `{"tenantId":"`+testkit.TenantB.String()+`",`, 1), nil))
	if errs["tenantId"] == nil {
		t.Fatalf("tenant en el cuerpo: %v", errs)
	}
}

func TestModificarEstablecimiento_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.New()
	rec := p.llamar(t, http.MethodPut, "/establecimientos/"+id.String(), p.admin(),
		strings.Replace(establecimientoOK, `"ubigeo":"020101"`, `"ubigeo":"020101","heredaDomicilioFiscal":true`, 1),
		map[string]string{"If-Match": `"2"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"3"` {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
	if p.org.id != id || p.org.version != 2 || !p.org.datos.HeredaDomicilioFiscal {
		t.Fatalf("llamada %+v", p.org)
	}
	if rec := p.llamar(t, http.MethodPut, "/establecimientos/no-es-uuid", p.admin(), establecimientoOK,
		map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusNotFound {
		t.Fatalf("id inválido: %d", rec.Code)
	}
	if rec := p.llamar(t, http.MethodPut, "/establecimientos/"+id.String(), p.admin(), establecimientoOK, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("sin If-Match: %d", rec.Code)
	}
	if rec := p.llamar(t, http.MethodPut, "/establecimientos/"+id.String(), p.admin(), `{`, map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusBadRequest {
		t.Fatalf("JSON roto: %d", rec.Code)
	}
	if p.org.llamadas != 1 {
		t.Fatalf("llamadas %d", p.org.llamadas)
	}
}

func TestCambiarEstado_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.New()
	for _, c := range []struct {
		accion string
		activo bool
	}{{"activar", true}, {"desactivar", false}} {
		rec := p.llamar(t, http.MethodPost, "/establecimientos/"+id.String()+"/"+c.accion, p.admin(), "", nil)
		if rec.Code != http.StatusNoContent || p.org.id != id || *p.org.activo != c.activo {
			t.Fatalf("%s: estado %d", c.accion, rec.Code)
		}
	}
	if rec := p.llamar(t, http.MethodPost, "/establecimientos/x/desactivar", p.admin(), "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("id inválido: %d", rec.Code)
	}
	p.org.err = dominio.Validacion("activo", "Es el último punto de venta activo de la empresa.")
	if errs := errores(t, p.llamar(t, http.MethodPost, "/establecimientos/"+id.String()+"/desactivar", p.admin(), "", nil)); errs["activo"] == nil {
		t.Fatalf("ORG-R5: %v", errs)
	}
}

// T1 escenarios 4 y 5: sin DELETE (ORG-R3) ni mutación por GET (L4) → 405.
func TestRutas_SinBorradoNiMutacionPorGET(t *testing.T) {
	p := nuevaPrueba(t)
	id := uuid.NewString()
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodDelete, "/establecimientos/" + id},
		{http.MethodGet, "/establecimientos/" + id + "/desactivar"},
		{http.MethodGet, "/establecimientos/" + id + "/activar"},
		{http.MethodGet, "/establecimientos/" + id},
		{http.MethodDelete, "/empresa"},
	} {
		rec := p.llamar(t, c.metodo, c.ruta, p.admin(), "", nil)
		if rec.Code != http.StatusMethodNotAllowed || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("%s %s: estado %d (%s), se esperaba 405 RFC 9457", c.metodo, c.ruta, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := p.llamar(t, http.MethodDelete, "/establecimientos/"+id, "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("405 sin token: %d, se esperaba 401", rec.Code)
	}
	if p.org.llamadas != 0 {
		t.Fatal("no debió llegar a los casos de uso")
	}
}
