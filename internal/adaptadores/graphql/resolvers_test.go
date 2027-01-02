package graphqlapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/lecturasmem"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

var (
	tenantA = uuid.MustParse("0193a1c0-0000-7000-8000-00000000000a")
	tenantB = uuid.MustParse("0193a1c0-0000-7000-8000-00000000000b")
	estA    = uuid.MustParse("0193a1c0-0000-7000-8000-2000000000a1")
	estA2   = uuid.MustParse("0193a1c0-0000-7000-8000-2000000000a2")
	estB    = uuid.MustParse("0193a1c0-0000-7000-8000-2000000000b1")
)

var huaraz = dominio.Distrito{Ubigeo: "020101", Nombre: "Huaraz", Provincia: dominio.Provincia{
	Codigo: "0201", Nombre: "Huaraz", Departamento: dominio.Departamento{Codigo: "02", Nombre: "Áncash"}}}

var independencia = dominio.Distrito{Ubigeo: "020105", Nombre: "Independencia", Provincia: huaraz.Provincia}

type sub struct {
	t   *testing.T
	idp *authkit.IdP
	mem *lecturasmem.Memoria
	h   http.Handler
}

// nuevo: tenant A con 2 establecimientos y 20 usuarios (la mitad con
// establecimientos asignados y DNI); tenant B con uno de cada.
func nuevo(t *testing.T) *sub {
	t.Helper()
	dni := dominio.TipoDocumento{Codigo: "1", Abreviatura: "DNI", Descripcion: "Documento Nacional de Identidad", SoloDigitos: true}
	mem := lecturasmem.Nueva([]dominio.Distrito{huaraz, independencia}, []dominio.TipoDocumento{dni})
	usuarios := make([]dominio.UsuarioEmpresa, 0, 20)
	for i := range 20 {
		u := dominio.UsuarioEmpresa{
			ID: fmt.Sprintf("sub-a-%02d", i), Email: fmt.Sprintf("u%02d@a.pe", i), Nombres: "Usuario",
			Apellidos: fmt.Sprintf("A %02d", i), Roles: []string{dominio.RolVendedor}, Estado: dominio.EstadoActivo,
			Establecimientos: dominio.Asignacion{Todos: true}, Version: 1,
		}
		if i%2 == 0 {
			doc := fmt.Sprintf("4%07d", i)
			u.TipoDocumento, u.NumeroDocumento = &dni.Codigo, &doc
			u.Establecimientos = dominio.Asignacion{IDs: []uuid.UUID{estA, estA2}}
		}
		usuarios = append(usuarios, u)
	}
	mem.Sembrar(lecturasmem.Tenant{
		Empresa: dominio.Empresa{ID: tenantA, RUC: "20100000001", RazonSocial: "Empresa A", Ubigeo: "020101", Version: 3},
		Establecimientos: []dominio.Establecimiento{
			{ID: estA, Nombre: "Principal", CodigoSunat: "0000", Ubigeo: "020101", Activo: true, EsPuntoVenta: true, Version: 1},
			{ID: estA2, Nombre: "Anexo", CodigoSunat: "0001", Ubigeo: "020105", Activo: true, EsAlmacen: true, Version: 1},
		},
		Usuarios: usuarios,
	})
	mem.Sembrar(lecturasmem.Tenant{
		Empresa:          dominio.Empresa{ID: tenantB, RUC: "20100000002", RazonSocial: "Empresa B", Ubigeo: "020101"},
		Establecimientos: []dominio.Establecimiento{{ID: estB, Nombre: "B", CodigoSunat: "0000", Ubigeo: "020101", Activo: true}},
		Usuarios:         []dominio.UsuarioEmpresa{{ID: "sub-b-00", Email: "b@b.pe", Nombres: "B", Apellidos: "B", Estado: dominio.EstadoActivo}},
	})
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := auth.HTTPMiddleware(v)(httpapi.RequiereEmpresa(graphqlapi.Handler(aplicacion.NuevasConsultas(mem))))
	return &sub{t: t, idp: idp, mem: mem, h: h}
}

func (s *sub) token(tid uuid.UUID, sub string, roles ...string) string {
	return s.idp.Firmar(s.idp.Usuario(tid, roles...).Con("sub", sub))
}

func (s *sub) admin(tid uuid.UUID) string    { return s.token(tid, "sub-admin", dominio.RolAdmin) }
func (s *sub) vendedor(tid uuid.UUID) string { return s.token(tid, "sub-a-00", dominio.RolVendedor) }

type respuesta struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Path       []any          `json:"path"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (r respuesta) codigos() []string {
	var out []string
	for _, e := range r.Errors {
		c, _ := e.Extensions["code"].(string)
		out = append(out, c)
	}
	return out
}

func (s *sub) http(token, consulta string, vars map[string]any) *httptest.ResponseRecorder {
	s.t.Helper()
	b, _ := json.Marshal(map[string]any{"query": consulta, "variables": vars})
	req := httptest.NewRequestWithContext(s.t.Context(), http.MethodPost, "/graphql", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func (s *sub) consultar(token, consulta string, vars map[string]any) respuesta {
	s.t.Helper()
	rec := s.http(token, consulta, vars)
	if rec.Code != http.StatusOK && rec.Code != http.StatusUnprocessableEntity {
		s.t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	var r respuesta
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		s.t.Fatalf("%v: %s", err, rec.Body)
	}
	return r
}

func ruta(m any, claves ...any) any {
	for _, k := range claves {
		switch c := k.(type) {
		case string:
			m = m.(map[string]any)[c]
		case int:
			m = m.([]any)[c]
		}
	}
	return m
}

func TestAutenticacionHTTP(t *testing.T) {
	s := nuevo(t)
	if rec := s.http("", `{ horaServidor }`, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("sin token: %d", rec.Code)
	}
	if rec := s.http(s.idp.Firmar(s.idp.Plataforma()), `{ horaServidor }`, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("platform-admin: %d", rec.Code)
	}
	if rec := s.http(s.idp.Firmar(s.idp.Servicio("svc-facturacion")), `{ horaServidor }`, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("cuenta de servicio: %d", rec.Code)
	}
}

func TestLecturasDeConfiguracion_CualquierUsuario(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.vendedor(tenantA), `{
	  empresaActual { id ruc ubigeo { ubigeo nombre provincia { nombre departamento { codigo nombre } } } version }
	  establecimientos { id nombre ubigeo { nombre } }
	  modulos { inventario version }
	  preferencias { impresionFormato version }
	  tasasImpuesto { id }
	  horaServidor
	}`, nil)
	if len(r.Errors) > 0 {
		t.Fatalf("errores: %+v", r.Errors)
	}
	if ruta(r.Data, "empresaActual", "ruc") != "20100000001" ||
		ruta(r.Data, "empresaActual", "ubigeo", "provincia", "departamento", "nombre") != "Áncash" {
		t.Fatalf("empresa: %v", r.Data["empresaActual"])
	}
	if len(r.Data["establecimientos"].([]any)) != 2 || ruta(r.Data, "establecimientos", 1, "ubigeo", "nombre") != "Independencia" {
		t.Fatalf("establecimientos: %v", r.Data["establecimientos"])
	}
	if ruta(r.Data, "preferencias", "impresionFormato") != "TICKET_80MM" {
		t.Fatalf("preferencias: %v", r.Data["preferencias"])
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}-05:00$`).MatchString(r.Data["horaServidor"].(string)) {
		t.Fatalf("horaServidor (America/Lima): %v", r.Data["horaServidor"])
	}
	// Ubigeo: un solo lote para la empresa y los dos establecimientos (sin N+1).
	if n := s.mem.Llamadas("DistritosPorUbigeo"); n != 1 {
		t.Fatalf("DistritosPorUbigeo: %d llamadas, se esperaba 1", n)
	}
}

func TestUsuarios_SoloConPermiso(t *testing.T) {
	s := nuevo(t)
	for _, consulta := range []string{
		`{ usuariosEmpresa { total } }`, `{ usuarioEmpresa(id: "sub-a-01") { id } }`, `{ rolesAsignables { codigo } }`,
	} {
		r := s.consultar(s.vendedor(tenantA), consulta, nil)
		if len(r.Errors) != 1 || r.codigos()[0] != graphqlapi.CodigoProhibido || r.Errors[0].Message != "No tiene permiso para esta operación." {
			t.Errorf("%s como vendedor: %+v", consulta, r.Errors)
		}
	}
}

func TestUsuarios_PaginaSinNMasUno(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.admin(tenantA), `query($b: String) {
	  usuariosEmpresa(buscar: $b, pagina: 0, tamano: 20) {
	    total pagina tamano
	    items { id email nombres apellidos roles estado todosEstablecimientos
	            tipoDocumento { abreviatura } numeroDocumento
	            establecimientos { id nombre ubigeo { nombre } } }
	  }
	  rolesAsignables { codigo nombre descripcion }
	}`, map[string]any{"b": nil})
	if len(r.Errors) > 0 {
		t.Fatalf("errores: %+v", r.Errors)
	}
	items := ruta(r.Data, "usuariosEmpresa", "items").([]any)
	if ruta(r.Data, "usuariosEmpresa", "total") != 20.0 || len(items) != 20 {
		t.Fatalf("página: %v", r.Data["usuariosEmpresa"])
	}
	if ruta(items, 0, "tipoDocumento", "abreviatura") != "DNI" || len(ruta(items, 0, "establecimientos").([]any)) != 2 ||
		len(ruta(items, 1, "establecimientos").([]any)) != 0 || ruta(items, 1, "todosEstablecimientos") != true {
		t.Fatalf("usuarios: %v / %v", items[0], items[1])
	}
	for metodo, want := range map[string]int{
		"Usuarios": 1, "EstablecimientosDeUsuarios": 1, "TiposDocumentoPorCodigo": 1, "DistritosPorUbigeo": 1,
	} {
		if n := s.mem.Llamadas(metodo); n != want {
			t.Errorf("%s: %d llamadas, se esperaba %d (DataLoader)", metodo, n, want)
		}
	}
	if roles := r.Data["rolesAsignables"].([]any); len(roles) != 5 || ruta(roles, 0, "codigo") != dominio.RolAdmin {
		t.Fatalf("rolesAsignables de un admin: %v", roles)
	}
}

func TestUsuarios_Validacion(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.admin(tenantA), `{ usuariosEmpresa(tamano: 500) { total } }`, nil)
	if len(r.Errors) != 1 || r.codigos()[0] != graphqlapi.CodigoEntrada || !strings.Contains(r.Errors[0].Message, "tamano") {
		t.Fatalf("tamano 500: %+v", r.Errors)
	}
	r = s.consultar(s.admin(tenantA), `{ tasasImpuesto(vigentesEn: "ayer") { id } }`, nil)
	if len(r.Errors) != 1 || r.codigos()[0] != graphqlapi.CodigoEntrada {
		t.Fatalf("vigentesEn inválida: %+v", r.Errors)
	}
}

func TestUsuarioEmpresa_OtroTenantEsNulo(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.admin(tenantA), `{ usuarioEmpresa(id: "sub-b-00") { id } }`, nil)
	if len(r.Errors) > 0 || r.Data["usuarioEmpresa"] != nil {
		t.Fatalf("usuario de B desde A: %+v", r)
	}
}

func TestMisEstablecimientos(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.vendedor(tenantA), `{ misEstablecimientos { id } }`, nil)
	if len(r.Errors) > 0 || len(r.Data["misEstablecimientos"].([]any)) != 2 {
		t.Fatalf("sub-a-00 (asignado a los dos): %+v", r)
	}
	r = s.consultar(s.token(tenantA, "sub-desconocido", dominio.RolVendedor), `{ misEstablecimientos { id } }`, nil)
	if len(r.Data["misEstablecimientos"].([]any)) != 0 {
		t.Fatalf("usuario sin perfil: %+v", r)
	}
}

const consultaEntidades = `query($r: [_Any!]!) { _entities(representations: $r) {
  ... on Establecimiento { id nombre ubigeo { nombre } }
  ... on Empresa { ruc }
  ... on UsuarioEmpresa { id nombres }
} }`

func TestEntidades_PorLotesYTenant(t *testing.T) {
	s := nuevo(t)
	reps := []any{
		map[string]any{"__typename": "Establecimiento", "id": estA.String()},
		map[string]any{"__typename": "Establecimiento", "id": estA2.String()},
		map[string]any{"__typename": "Establecimiento", "id": estB.String()}, // de B: nulo
		map[string]any{"__typename": "Establecimiento", "id": "no-es-uuid"},
		map[string]any{"__typename": "Empresa", "id": tenantA.String()},
		map[string]any{"__typename": "UsuarioEmpresa", "id": "sub-a-03"},
		map[string]any{"__typename": "UsuarioEmpresa", "id": "sub-b-00"}, // de B: nulo
	}
	r := s.consultar(s.vendedor(tenantA), consultaEntidades, map[string]any{"r": reps})
	if len(r.Errors) > 0 {
		t.Fatalf("errores: %+v", r.Errors)
	}
	ents := r.Data["_entities"].([]any)
	if ruta(ents, 0, "nombre") != "Principal" || ruta(ents, 1, "ubigeo", "nombre") != "Independencia" ||
		ents[2] != nil || ents[3] != nil || ruta(ents, 4, "ruc") != "20100000001" ||
		ruta(ents, 5, "nombres") != "Usuario" || ents[6] != nil {
		t.Fatalf("entidades: %v", ents)
	}
	for metodo, want := range map[string]int{"EstablecimientosPorID": 1, "UsuariosPorID": 1, "DistritosPorUbigeo": 1} {
		if n := s.mem.Llamadas(metodo); n != want {
			t.Errorf("%s: %d llamadas, se esperaba %d (GQL-R2)", metodo, n, want)
		}
	}
}

// Un vendedor resuelve al usuario de una venta por id, pero no sus datos
// personales (decisión de T8): error FORBIDDEN en el campo.
func TestEntidades_UsuarioSinDatosPersonales(t *testing.T) {
	s := nuevo(t)
	reps := map[string]any{"r": []any{map[string]any{"__typename": "UsuarioEmpresa", "id": "sub-a-02"}}}
	r := s.consultar(s.vendedor(tenantA), `query($r: [_Any!]!) { _entities(representations: $r) {
	  ... on UsuarioEmpresa { nombres numeroDocumento telefono } } }`, reps)
	if len(r.Errors) != 2 || r.codigos()[0] != graphqlapi.CodigoProhibido || ruta(r.Data, "_entities", 0, "nombres") != "Usuario" ||
		ruta(r.Data, "_entities", 0, "numeroDocumento") != nil {
		t.Fatalf("vendedor: %+v", r)
	}
	r = s.consultar(s.admin(tenantA), `query($r: [_Any!]!) { _entities(representations: $r) {
	  ... on UsuarioEmpresa { email numeroDocumento } } }`, reps)
	if len(r.Errors) > 0 || ruta(r.Data, "_entities", 0, "email") != "u02@a.pe" {
		t.Fatalf("admin: %+v", r)
	}
}

func TestCatalogos(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.vendedor(tenantB), `{
	  departamentos { codigo nombre }
	  provincias(departamento: "02") { codigo departamento { nombre } }
	  distritos(provincia: "0201") { ubigeo provincia { codigo } }
	  tiposDocumentoIdentidad { codigo abreviatura soloDigitos longitudMin }
	}`, nil)
	if len(r.Errors) > 0 || len(r.Data["distritos"].([]any)) != 2 || ruta(r.Data, "provincias", 0, "departamento", "nombre") != "Áncash" ||
		ruta(r.Data, "tiposDocumentoIdentidad", 0, "longitudMin") != nil {
		t.Fatalf("catálogos: %+v", r)
	}
}

// R165: el error interno no filtra detalles; extensions solo con code.
func TestErrores_Enmascarados(t *testing.T) {
	s := nuevo(t)
	s.mem.Fallar = errors.New(`pq: relation "usuarios_empresa" SELECT secreto`)
	r := s.consultar(s.admin(tenantA), `{ establecimientos { id } preferencias { version } }`, nil)
	if len(r.Errors) == 0 {
		t.Fatal("se esperaban errores")
	}
	for _, e := range r.Errors {
		if e.Message != "Error interno." || e.Extensions["code"] != graphqlapi.CodigoInterno || len(e.Extensions) != 1 {
			t.Errorf("error no enmascarado: %+v", e)
		}
	}
	// Los errores de la consulta conservan el código de gqlgen.
	r = s.consultar(s.admin(tenantA), `{ noExiste }`, nil)
	if len(r.Errors) != 1 || r.codigos()[0] != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("validación: %+v", r.Errors)
	}
}

// El subgrafo publica el SDL del contrato (_service, composición).
func TestService_SDL(t *testing.T) {
	s := nuevo(t)
	r := s.consultar(s.vendedor(tenantA), `{ _service { sdl } }`, nil)
	sdl, _ := ruta(r.Data, "_service", "sdl").(string)
	contrato, err := os.ReadFile("../../../contratos/graphql/organizacion.graphql")
	if err != nil {
		t.Fatal(err)
	}
	for _, linea := range []string{`type Empresa @key(fields: "id")`, `type Establecimiento @key(fields: "id")`,
		`type UsuarioEmpresa @key(fields: "id")`, "usuariosEmpresa(buscar: String, pagina: Int = 0, tamano: Int = 20): UsuarioEmpresaPagina!"} {
		if !strings.Contains(sdl, linea) || !strings.Contains(string(contrato), linea) {
			t.Errorf("SDL sin %q", linea)
		}
	}
}

// Los lotes de las listas no dependen de la espera del DataLoader (CI lenta
// o -race): con 1 ns, igual una llamada por nivel.
func TestLotes_SinDependerDelTiempo(t *testing.T) {
	defer graphqlapi.ConEsperaLote(time.Nanosecond)()
	s := nuevo(t)
	r := s.consultar(s.admin(tenantA), `{
	  usuariosEmpresa(tamano: 20) { items { tipoDocumento { codigo } establecimientos { ubigeo { nombre } } } }
	}`, nil)
	if len(r.Errors) > 0 {
		t.Fatalf("errores: %+v", r.Errors)
	}
	reps := []any{}
	for _, id := range []uuid.UUID{estA, estA2, estB} {
		reps = append(reps, map[string]any{"__typename": "Establecimiento", "id": id.String()})
	}
	for i := range 10 {
		reps = append(reps, map[string]any{"__typename": "UsuarioEmpresa", "id": fmt.Sprintf("sub-a-%02d", i)})
	}
	r = s.consultar(s.admin(tenantA), `query($r: [_Any!]!) { _entities(representations: $r) {
	  ... on Establecimiento { ubigeo { nombre } }
	  ... on UsuarioEmpresa { tipoDocumento { codigo } establecimientos { ubigeo { nombre } } } } }`, map[string]any{"r": reps})
	if len(r.Errors) > 0 {
		t.Fatalf("errores: %+v", r.Errors)
	}
	for metodo, want := range map[string]int{
		"EstablecimientosDeUsuarios": 2, "TiposDocumentoPorCodigo": 2, "EstablecimientosPorID": 1, "UsuariosPorID": 1,
	} {
		if n := s.mem.Llamadas(metodo); n != want {
			t.Errorf("%s: %d llamadas, se esperaba %d", metodo, n, want)
		}
	}
	// Ubigeo: página (1) + _entities: establecimientos (1) y los de usuarios (1).
	if n := s.mem.Llamadas("DistritosPorUbigeo"); n > 3 {
		t.Errorf("DistritosPorUbigeo: %d llamadas, se esperaban ≤ 3", n)
	}
}

// Una lista es una sola lectura aunque encolar sus claves tarde más que la
// espera del DataLoader (goroutine pausada en CI).
func TestCargarVarios_UnaLectura(t *testing.T) {
	defer graphqlapi.ConEsperaLote(time.Nanosecond)()
	n, err := graphqlapi.LlamadasCargarVarios(t.Context(), 50_000)
	if err != nil || n != 1 {
		t.Fatalf("%d lecturas, se esperaba 1; err=%v", n, err)
	}
}
