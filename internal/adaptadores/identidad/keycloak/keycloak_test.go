package keycloak

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// kcFalso: Admin API mínima. responder decide por "MÉTODO ruta" (sin query).
type kcFalso struct {
	mu        sync.Mutex
	pedidas   []string // "MÉTODO ruta?query"
	cuerpos   map[string]string
	tokens    int
	responder func(w http.ResponseWriter, r *http.Request) bool
}

func nuevoKC(t *testing.T, responder func(w http.ResponseWriter, r *http.Request) bool) (*kcFalso, *Cliente) {
	t.Helper()
	k := &kcFalso{responder: responder, cuerpos: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/sisventas/protocol/openid-connect/token" {
			k.mu.Lock()
			k.tokens++
			k.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"tok","token_type":"Bearer","expires_in":300}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		ruta := strings.TrimPrefix(r.URL.Path, "/admin/realms/sisventas")
		k.mu.Lock()
		k.pedidas = append(k.pedidas, r.Method+" "+ruta+query(r))
		k.cuerpos[r.Method+" "+ruta] = string(b)
		k.mu.Unlock()
		if !k.responder(w, r) {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := Nuevo(Config{URL: srv.URL, Realm: "sisventas", ClientID: "svc-organizacion", ClientSecret: "s",
		ClienteSPA: "sisventas-spa", RedirectURI: "https://app.x/", Timeout: 2 * time.Second, Intentos: 3,
		BreakerFallos: 5, BreakerPausa: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	c.esperar = func(context.Context, time.Duration) error { return nil }
	return k, c
}

func query(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return ""
	}
	return "?" + r.URL.RawQuery
}

func (k *kcFalso) llamadas(prefijo string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, p := range k.pedidas {
		if strings.HasPrefix(p, prefijo) {
			n++
		}
	}
	return n
}

func ruta(r *http.Request) string {
	return r.Method + " " + strings.TrimPrefix(r.URL.Path, "/admin/realms/sisventas")
}

func jsonW(w http.ResponseWriter, estado int, v any) bool {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
	return true
}

var (
	tenantA = uuid.MustParse("01938f00-0000-7000-8000-00000000000a")
	orgA    = "c683aafa-bc95-42f9-a8c4-45435f2bb789"
	usuario = "7d1f2c3a-4b5e-4f60-8a71-92b3c4d5e6f7"
)

// organizaciones: lista con el tenant A en la segunda página.
func organizaciones(w http.ResponseWriter, r *http.Request) bool {
	if ruta(r) != "GET /organizations" {
		return false
	}
	if r.URL.Query().Get("first") == "0" {
		orgs := make([]map[string]string, tamanoPaginaOrgs)
		for i := range orgs {
			orgs[i] = map[string]string{"id": uuid.NewString(), "alias": uuid.NewString()}
		}
		return jsonW(w, 200, orgs)
	}
	return jsonW(w, 200, []map[string]string{{"id": orgA, "alias": tenantA.String()}})
}

func grupos(w http.ResponseWriter, r *http.Request) bool {
	if ruta(r) != "GET /organizations/"+orgA+"/groups" {
		return false
	}
	return jsonW(w, 200, []map[string]string{
		{"id": "g-vend", "name": "rol-vendedor"}, {"id": "g-caj", "name": "rol-cajero"}, {"id": "g-x", "name": "otro"},
	})
}

func TestCrearUsuario_Keycloak(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if ruta(r) == "POST /users" {
			w.Header().Set("Location", "http://kc/admin/realms/sisventas/users/"+usuario)
			w.WriteHeader(http.StatusCreated)
			return true
		}
		return false
	})
	id, err := c.CrearUsuario(t.Context(), aplicacion.UsuarioIdP{Email: "a@b.pe", Nombres: "A", Apellidos: "B", Op: "op-1", MfaRequerido: true})
	if err != nil || id != usuario {
		t.Fatalf("%v %q", err, id)
	}
	var rep map[string]any
	_ = json.Unmarshal([]byte(k.cuerpos["POST /users"]), &rep)
	attrs := rep["attributes"].(map[string]any)
	if rep["username"] != "a@b.pe" || rep["enabled"] != true || rep["emailVerified"] != false ||
		attrs["creado_por_op"].([]any)[0] != "op-1" || attrs["mfa_requerido"].([]any)[0] != "true" {
		t.Fatalf("representación %v", rep)
	}
	if k.tokens != 1 {
		t.Fatalf("tokens %d", k.tokens)
	}
}

func TestCrearUsuario_EmailExistente(t *testing.T) {
	_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		return jsonW(w, http.StatusConflict, map[string]string{"errorMessage": "User exists with same email"})
	})
	if _, err := c.CrearUsuario(t.Context(), aplicacion.UsuarioIdP{Email: "a@b.pe", Op: "x"}); !errors.Is(err, aplicacion.ErrEmailEnIdP) {
		t.Fatalf("%v", err)
	}
}

// POST /users no se reintenta; si la respuesta se pierde (5xx), busca por
// email un usuario con el mismo creado_por_op.
func TestCrearUsuario_RespuestaPerdida(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch ruta(r) {
		case "POST /users":
			w.WriteHeader(http.StatusBadGateway)
			return true
		case "GET /users":
			return jsonW(w, 200, []map[string]string{{"id": usuario, "email": "A@b.pe"}})
		case "GET /users/" + usuario:
			return jsonW(w, 200, map[string]any{"id": usuario, "attributes": map[string][]string{"creado_por_op": {"op-1"}}})
		}
		return false
	})
	id, err := c.CrearUsuario(t.Context(), aplicacion.UsuarioIdP{Email: "a@b.pe", Op: "op-1"})
	if err != nil || id != usuario || k.llamadas("POST /users") != 1 {
		t.Fatalf("%v %q posts=%d", err, id, k.llamadas("POST /users"))
	}
	if _, err := c.CrearUsuario(t.Context(), aplicacion.UsuarioIdP{Email: "a@b.pe", Op: "otra"}); err == nil {
		t.Fatal("con otro creado_por_op no es de esta operación")
	}
}

// Las llamadas idempotentes se reintentan ante 5xx; las demás no.
func TestReintentos(t *testing.T) {
	var n int
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch ruta(r) {
		case "POST /users/" + usuario + "/logout":
			n++
			if n < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return true
		case "PUT /users/" + usuario + "/execute-actions-email":
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	})
	if err := c.CerrarSesiones(t.Context(), usuario); err != nil || n != 3 {
		t.Fatalf("%v intentos %d", err, n)
	}
	if err := c.EnviarInvitacion(t.Context(), usuario, false); estadoHTTP(err) != 500 || k.llamadas("PUT /users/"+usuario+"/execute") != 1 {
		t.Fatalf("%v", err)
	}
	// Un 4xx no se reintenta.
	if err := c.Habilitar(t.Context(), "inexistente", true); !errors.Is(err, dominio.ErrNoEncontrado) || k.llamadas("GET /users/inexistente") != 1 {
		t.Fatalf("%v", err)
	}
}

func TestEnviarInvitacion_Acciones(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusNoContent)
		return true
	})
	if err := c.EnviarInvitacion(t.Context(), usuario, true); err != nil {
		t.Fatal(err)
	}
	if k.cuerpos["PUT /users/"+usuario+"/execute-actions-email"] != `["VERIFY_EMAIL","UPDATE_PASSWORD","CONFIGURE_TOTP"]` ||
		!strings.Contains(k.pedidas[0], "client_id=sisventas-spa") || !strings.Contains(k.pedidas[0], "redirect_uri=https%3A%2F%2Fapp.x%2F") ||
		!strings.Contains(k.pedidas[0], "lifespan=259200") {
		t.Fatalf("%v %v", k.pedidas, k.cuerpos)
	}
}

// El breaker se abre tras los fallos seguidos y deja de llamar al IdP.
func TestBreaker(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	})
	ahora := time.Now()
	c.breaker.ahora = func() time.Time { return ahora }
	_ = c.CerrarSesiones(t.Context(), usuario) // 3 intentos
	_ = c.CerrarSesiones(t.Context(), usuario) // 2 más → 5: abierto
	antes := k.llamadas("POST")
	if err := c.CerrarSesiones(t.Context(), usuario); !errors.Is(err, ErrCircuitoAbierto) || k.llamadas("POST") != antes {
		t.Fatalf("%v llamadas %d → %d", err, antes, k.llamadas("POST"))
	}
	// Tras la pausa, una prueba (medio abierto); falla → vuelve a abrirse.
	ahora = ahora.Add(2 * time.Minute)
	_ = c.CerrarSesiones(t.Context(), usuario)
	if k.llamadas("POST") != antes+1 {
		t.Fatalf("medio abierto: %d", k.llamadas("POST")-antes)
	}
	if err := c.CerrarSesiones(t.Context(), usuario); !errors.Is(err, ErrCircuitoAbierto) {
		t.Fatalf("%v", err)
	}
}

func TestBreaker_SeCierra(t *testing.T) {
	ahora := time.Now()
	b := nuevoBreaker(2, time.Second, func() time.Time { return ahora })
	b.resultado(false)
	b.resultado(false)
	if b.permitir() == nil {
		t.Fatal("abierto")
	}
	ahora = ahora.Add(2 * time.Second)
	if b.permitir() != nil || b.permitir() == nil {
		t.Fatal("medio abierto: solo una prueba")
	}
	b.resultado(true)
	if b.permitir() != nil {
		t.Fatal("cerrado tras la prueba")
	}
}

// La organización se busca por alias paginando, se guarda en caché y se
// vuelve a buscar si dio 404.
func TestOrganizacion_CacheYGrupos(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		return organizaciones(w, r) || grupos(w, r)
	})
	faltan, err := c.RolesSinGrupo(t.Context(), tenantA, []string{"vendedor", "almacenero", "cajero"})
	if err != nil || len(faltan) != 1 || faltan[0] != "almacenero" {
		t.Fatalf("%v %v", err, faltan)
	}
	if _, err := c.RolesSinGrupo(t.Context(), tenantA, []string{"vendedor"}); err != nil || k.llamadas("GET /organizations?") != 2 {
		t.Fatalf("%v listados %d (la segunda vez sale de la caché)", err, k.llamadas("GET /organizations?"))
	}
	if _, err := c.RolesSinGrupo(t.Context(), uuid.New(), nil); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("tenant sin organización: %v", err)
	}
}

func TestCambiarRoles_Grupos(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if organizaciones(w, r) || grupos(w, r) {
			return true
		}
		switch ruta(r) {
		case "PUT /organizations/" + orgA + "/groups/g-vend/members/" + usuario:
			w.WriteHeader(http.StatusNoContent)
			return true
		case "PUT /organizations/" + orgA + "/groups/g-caj/members/" + usuario:
			w.WriteHeader(http.StatusConflict) // ya era miembro: éxito
			return true
		case "DELETE /organizations/" + orgA + "/groups/g-caj/members/" + usuario:
			w.WriteHeader(http.StatusNotFound) // no era miembro: éxito
			return true
		}
		return false
	})
	if err := c.CambiarRoles(t.Context(), tenantA, usuario, []string{"vendedor"}, []string{"cajero", "almacenero"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CambiarRoles(t.Context(), tenantA, usuario, []string{"cajero"}, nil); err != nil {
		t.Fatalf("ya miembro: %v", err)
	}
	if err := c.CambiarRoles(t.Context(), tenantA, usuario, []string{"almacenero"}, nil); !errors.Is(err, aplicacion.ErrRolSinGrupo) {
		t.Fatalf("%v", err)
	}
	if k.llamadas("DELETE") != 1 {
		t.Fatalf("quitar un grupo inexistente no llama: %v", k.pedidas)
	}
}

func TestMiembros(t *testing.T) {
	_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if organizaciones(w, r) {
			return true
		}
		switch ruta(r) {
		case "POST /organizations/" + orgA + "/members":
			w.WriteHeader(http.StatusConflict) // ya miembro
			return true
		case "DELETE /organizations/" + orgA + "/members/" + usuario:
			w.WriteHeader(http.StatusNotFound)
			return true
		case "GET /organizations/members/" + usuario + "/organizations":
			return jsonW(w, 200, []map[string]string{{"alias": tenantA.String()}, {"alias": "no-uuid"}})
		}
		return false
	})
	if err := c.AgregarMiembro(t.Context(), tenantA, usuario); err != nil {
		t.Fatal(err)
	}
	if err := c.QuitarMiembro(t.Context(), tenantA, usuario); err != nil {
		t.Fatal(err)
	}
	if es, err := c.EmpresasDelUsuario(t.Context(), usuario); err != nil || len(es) != 1 || es[0] != tenantA {
		t.Fatalf("%v %v", err, es)
	}
}

// Solo borra el usuario creado por la operación (compensación).
func TestBorrarUsuarioCreado(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch ruta(r) {
		case "GET /users/" + usuario:
			return jsonW(w, 200, map[string]any{"id": usuario, "attributes": map[string][]string{"creado_por_op": {"op-1"}}})
		case "DELETE /users/" + usuario:
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		return false
	})
	if err := c.BorrarUsuarioCreado(t.Context(), usuario, "otra"); !errors.Is(err, aplicacion.ErrOtraOperacion) || k.llamadas("DELETE") != 0 {
		t.Fatalf("otra operación: %v", err)
	}
	if err := c.BorrarUsuarioCreado(t.Context(), usuario, "op-1"); err != nil || k.llamadas("DELETE") != 1 {
		t.Fatalf("%v", err)
	}
	if err := c.BorrarUsuarioCreado(t.Context(), "ya-borrado", "op-1"); err != nil {
		t.Fatalf("inexistente: %v", err)
	}
}

// Los PUT de usuario mandan la representación completa (no borran
// atributos del perfil) sin el campo access.
func TestModificarUsuario_RepresentacionCompleta(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch ruta(r) {
		case "GET /users/" + usuario:
			return jsonW(w, 200, map[string]any{"id": usuario, "enabled": true, "emailVerified": true,
				"requiredActions": []string{}, "access": map[string]bool{"manage": true},
				"attributes": map[string][]string{"legacy_user_id": {"7"}}})
		case "PUT /users/" + usuario:
			w.WriteHeader(http.StatusNoContent)
			return true
		case "GET /users/" + usuario + "/credentials":
			return jsonW(w, 200, []map[string]string{{"id": "c1", "type": "password"}, {"id": "c2", "type": "otp"}})
		case "DELETE /users/" + usuario + "/credentials/c2":
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		return false
	})
	if err := c.FijarMfaRequerido(t.Context(), usuario, true); err != nil {
		t.Fatal(err)
	}
	var rep map[string]any
	_ = json.Unmarshal([]byte(k.cuerpos["PUT /users/"+usuario]), &rep)
	attrs := rep["attributes"].(map[string]any)
	if attrs["legacy_user_id"] == nil || attrs["mfa_requerido"].([]any)[0] != "true" || rep["access"] != nil {
		t.Fatalf("%v", rep)
	}
	if err := c.RestablecerOTP(t.Context(), usuario); err != nil || k.llamadas("DELETE /users/"+usuario+"/credentials/c2") != 1 {
		t.Fatalf("%v", err)
	}
	_ = json.Unmarshal([]byte(k.cuerpos["PUT /users/"+usuario]), &rep)
	if acc, _ := rep["requiredActions"].([]any); len(acc) != 1 || acc[0] != "CONFIGURE_TOTP" {
		t.Fatalf("%v", rep)
	}
	est, err := c.EstadoUsuario(t.Context(), usuario)
	if err != nil || !est.Habilitado || est.Pendiente {
		t.Fatalf("%v %+v", err, est)
	}
}

func TestFijarMfaOrganizacion(t *testing.T) {
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if organizaciones(w, r) {
			return true
		}
		switch ruta(r) {
		case "GET /organizations/" + orgA:
			return jsonW(w, 200, map[string]any{"id": orgA, "attributes": map[string][]string{"ruc": {"20000000001"}}})
		case "PUT /organizations/" + orgA:
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		return false
	})
	if err := c.FijarMfaOrganizacion(t.Context(), tenantA, true); err != nil {
		t.Fatal(err)
	}
	if b := k.cuerpos["PUT /organizations/"+orgA]; !strings.Contains(b, `"mfa_obligatorio_admins":["true"]`) || !strings.Contains(b, "20000000001") {
		t.Fatal(b)
	}
}

func TestNuevo_ConfigIncompleta(t *testing.T) {
	if _, err := Nuevo(Config{URL: "http://kc"}); err == nil {
		t.Fatal("sin secreto ni redirect")
	}
	base := Config{URL: "http://kc", ClientSecret: "s", RedirectURI: "https://app.x/"}
	for _, v := range []time.Duration{time.Minute, 31 * 24 * time.Hour, -time.Hour} {
		c := base
		c.VigenciaInvitacion = v
		if _, err := Nuevo(c); err == nil {
			t.Errorf("vigencia %s fuera de rango", v)
		}
	}
	c, err := Nuevo(base)
	if err != nil || c.cfg.VigenciaInvitacion != 72*time.Hour {
		t.Fatalf("predeterminada: %v %v", err, c)
	}
}

// MiembrosOrganizacion pagina miembros y miembros de cada grupo rol-*; un
// miembro de grupo que no es de la organización no recibe el rol.
func TestMiembrosOrganizacion(t *testing.T) {
	otro := "9e8d7c6b-5a49-4382-9170-6f5e4d3c2b1a"
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		base := "/organizations/" + orgA
		switch ruta(r) {
		case "GET " + base + "/members":
			if r.URL.Query().Get("first") == "0" {
				ms := make([]map[string]any, tamanoPaginaMiembros)
				for i := range ms {
					ms[i] = map[string]any{"id": uuid.NewString(), "email": "x@y.pe", "enabled": true}
				}
				ms[0] = map[string]any{"id": usuario, "email": "ana@empresa.pe", "enabled": false}
				return jsonW(w, 200, ms)
			}
			return jsonW(w, 200, []map[string]any{{"id": otro, "email": "bea@empresa.pe", "enabled": true}})
		case "GET " + base + "/groups/g-vend/members":
			return jsonW(w, 200, []map[string]any{{"id": usuario}, {"id": otro}, {"id": "ajeno"}})
		case "GET " + base + "/groups/g-caj/members":
			return jsonW(w, 200, []map[string]any{{"id": usuario}})
		}
		return organizaciones(w, r) || grupos(w, r)
	})
	ms, err := c.MiembrosOrganizacion(t.Context(), tenantA)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != tamanoPaginaMiembros+1 {
		t.Fatalf("%d miembros", len(ms))
	}
	if m := ms[0]; m.ID != usuario || m.Email != "ana@empresa.pe" || m.Habilitado || strings.Join(m.Roles, ",") != "cajero,vendedor" {
		t.Fatalf("miembro %+v", m)
	}
	if m := ms[len(ms)-1]; m.ID != otro || !m.Habilitado || strings.Join(m.Roles, ",") != "vendedor" {
		t.Fatalf("miembro %+v", m)
	}
	if k.llamadas("GET /organizations/"+orgA+"/members") != 2 {
		t.Fatal("dos páginas de miembros")
	}

	// Sin organización → ErrNoEncontrado.
	_, c2 := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool { return jsonW(w, 200, []any{}) })
	if _, err := c2.MiembrosOrganizacion(t.Context(), tenantA); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("err = %v", err)
	}
}
