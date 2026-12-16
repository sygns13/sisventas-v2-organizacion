//go:build e2e

package e2e_test

// Flujo de invitación de punta a punta (03-organizacion T6) por Traefik y el
// Keycloak del compose: el empresa-admin de B (semilla) da de alta a un
// vendedor; la invitación llega a Mailpit; el vendedor abre el enlace, pone
// su contraseña y obtiene un token de la empresa B con roles=[vendedor].
// Además: empresa-admin no asigna empresa-owner (403) y un vendedor no crea
// usuarios (403). Lee además SV_PG_ORGANIZACION_PLATAFORMA_PASSWORD (deja la
// empresa B de la semilla en la BD del servicio, como orgctl).

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

var (
	reEnlace = regexp.MustCompile(`https://[^\s"'<>]*login-actions/action-token\?[^\s"'<>]+`)
	reAccion = regexp.MustCompile(`<form[^>]*action="([^"]+)"`)
	reSeguir = regexp.MustCompile(`href="([^"]*login-actions/action-token[^"]*)"`)
)

func desescapar(s string) string { return strings.ReplaceAll(s, "&amp;", "&") }

// enlaceInvitacion espera (≤ 20 s) el correo de invitación en Mailpit.
func enlaceInvitacion(t *testing.T, c *http.Client, mailpit, email string) string {
	t.Helper()
	for range 40 {
		r := pedir(t, c, http.MethodGet, mailpit+"/api/v1/search?query="+url.QueryEscape(`to:"`+email+`"`), nil, "")
		var res struct{ Messages []struct{ ID string } }
		_ = json.Unmarshal(r.cuerpo, &res)
		if len(res.Messages) > 0 {
			m := pedir(t, c, http.MethodGet, mailpit+"/api/v1/message/"+res.Messages[0].ID, nil, "")
			var msg struct{ Text, HTML string }
			_ = json.Unmarshal(m.cuerpo, &msg)
			if e := reEnlace.FindString(msg.Text + " " + msg.HTML); e != "" {
				return desescapar(e)
			}
			t.Fatal("la invitación no trae el enlace action-token")
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("no llegó la invitación a Mailpit para %s", email)
	return ""
}

// completarInvitacion abre el enlace en un navegador nuevo y fija la
// contraseña (UPDATE_PASSWORD; el enlace verifica el email).
func completarInvitacion(t *testing.T, base *http.Client, enlace, pass string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	nav := &http.Client{Transport: base.Transport, Jar: jar, Timeout: base.Timeout}
	kc.Pausa()
	r := pedir(t, nav, http.MethodGet, enlace, nil, "")
	if !strings.Contains(string(r.cuerpo), "password-new") {
		// KC puede mostrar primero "Haga clic aquí para continuar".
		if m := reSeguir.FindStringSubmatch(string(r.cuerpo)); m != nil {
			sig := desescapar(m[1])
			if strings.HasPrefix(sig, "/") {
				u, _ := url.Parse(enlace)
				sig = u.Scheme + "://" + u.Host + sig
			}
			kc.Pausa()
			r = pedir(t, nav, http.MethodGet, sig, nil, "")
		}
	}
	m := reAccion.FindStringSubmatch(string(r.cuerpo))
	if !strings.Contains(string(r.cuerpo), "password-new") || m == nil {
		t.Fatalf("el enlace no lleva al formulario de contraseña (%d)", r.estado)
	}
	form := url.Values{"password-new": {pass}, "password-confirm": {pass}}
	kc.Pausa()
	r = pedir(t, nav, http.MethodPost, desescapar(m[1]),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, form.Encode())
	if r.estado >= 400 || strings.Contains(string(r.cuerpo), "password-new") {
		t.Fatalf("no aceptó la contraseña (%d)", r.estado)
	}
}

// rolesDelToken: tenant (único) y roles del claim tenant del access token.
func rolesDelToken(t *testing.T, tok string) (string, []string) {
	t.Helper()
	partes := strings.Split(tok, ".")
	if len(partes) != 3 {
		t.Fatal("token mal formado")
	}
	b, err := base64.RawURLEncoding.DecodeString(partes[1])
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Tenant map[string]struct {
			ResourceAccess map[string]struct {
				Roles []string `json:"roles"`
			} `json:"resource_access"`
		} `json:"tenant"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Tenant) != 1 {
		t.Fatalf("se esperaba una empresa en el token, hay %d", len(c.Tenant))
	}
	for tid, v := range c.Tenant {
		var roles []string
		for _, ra := range v.ResourceAccess {
			roles = append(roles, ra.Roles...)
		}
		slices.Sort(roles)
		return tid, roles
	}
	return "", nil
}

func TestE2E_InvitacionUsuario(t *testing.T) {
	dom := env(t, "SV_DOMINIO", "sisventas.localhost")
	api := "https://app." + dom + "/api/" + svc
	mailpit := "https://mail." + dom
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dom+"/realms/sisventas", c)

	// Empresa B de la semilla en la BD del servicio (como orgctl; idempotente).
	plat := conectar(t, "plataforma")
	if _, err := plat.Exec(t.Context(), `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
	    VALUES ($1, '20999999992', 'Empresa B (semilla e2e)', 'Av. Prueba 1', '150101', 'ACTIVA')
	    ON CONFLICT (id) DO NOTHING`, kc.TenantB); err != nil {
		t.Fatal(err)
	}

	admin := idp.Token(t, kc.AdminB)
	cab := func(tok string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString()}
	}
	email := fmt.Sprintf("e2e-vend-%s@prueba.test", strings.ToLower(kc.Aleatorio(6)))
	cuerpo := func(rol string) string {
		return fmt.Sprintf(`{"email":%q,"nombres":"Vendedor","apellidos":"E2E","roles":[%q],"establecimientos":{"todos":true,"ids":[]}}`, email, rol)
	}

	// 1. empresa-admin no asigna empresa-owner (IDN-R4).
	if r := pedir(t, c, http.MethodPost, api+"/usuarios", cab(admin), cuerpo("empresa-owner")); r.estado != http.StatusForbidden {
		t.Fatalf("admin asigna owner = %d %s, se esperaba 403", r.estado, r.cuerpo)
	}
	// 2. Un vendedor no crea usuarios (sin usuarios:gestionar).
	if r := pedir(t, c, http.MethodPost, api+"/usuarios", cab(idp.Token(t, kc.VendA)), cuerpo("cajero")); r.estado != http.StatusForbidden {
		t.Fatalf("vendedor crea usuario = %d %s, se esperaba 403", r.estado, r.cuerpo)
	}

	// 3. Alta del vendedor.
	r := pedir(t, c, http.MethodPost, api+"/usuarios", cab(admin), cuerpo("vendedor"))
	if r.estado != http.StatusCreated {
		t.Fatalf("alta = %d %s", r.estado, r.cuerpo)
	}
	var creado struct {
		ID     string `json:"id"`
		Estado string `json:"estado"`
	}
	_ = json.Unmarshal(r.cuerpo, &creado)
	// Deja el realm limpio: borra al usuario sintético del IdP (defer: en
	// t.Cleanup el contexto de la prueba ya está cancelado).
	defer idp.Admin(t, http.MethodDelete, "/users/"+creado.ID, nil, nil)
	if creado.Estado != "INVITADO" {
		t.Fatalf("estado %q", creado.Estado)
	}

	// 4. Invitación en Mailpit → contraseña → token de B con roles=[vendedor].
	enlace := enlaceInvitacion(t, c, mailpit, email)
	pass := "Inv-" + kc.Aleatorio(16) + "-9z"
	completarInvitacion(t, c, enlace, pass)
	tok, err := idp.NuevaSesion(t).Login(email, pass)
	if err != nil {
		t.Fatalf("login del vendedor invitado: %v", err)
	}
	tid, roles := rolesDelToken(t, tok)
	if tid != kc.TenantB.String() || !slices.Equal(roles, []string{"vendedor"}) {
		t.Fatalf("token: tenant %s roles %v", tid, roles)
	}
	// Con su token real, tampoco gestiona usuarios.
	if r := pedir(t, c, http.MethodPost, api+"/usuarios/"+creado.ID+"/desactivar", cab(tok), ""); r.estado != http.StatusForbidden {
		t.Fatalf("vendedor invitado desactiva = %d", r.estado)
	}
	// 5. El admin lo desactiva: deshabilitado en el IdP (solo estaba en B).
	if r := pedir(t, c, http.MethodPost, api+"/usuarios/"+creado.ID+"/desactivar", cab(admin), ""); r.estado != http.StatusNoContent {
		t.Fatalf("desactivar = %d %s", r.estado, r.cuerpo)
	}
	var u struct{ Enabled bool }
	idp.Admin(t, http.MethodGet, "/users/"+creado.ID, nil, &u)
	if u.Enabled {
		t.Fatal("desactivado en su única empresa: debe quedar deshabilitado en el IdP")
	}
}
