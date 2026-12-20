//go:build e2e

package e2e_test

// Flujo funcional de punta a punta (03-organizacion T11) con el token real del
// empresa-admin de B (semilla): login → editar empresa → crear establecimiento
// → crear usuario (REST por Traefik) → leer todo por GraphQL. El subgrafo no
// tiene ruta en Traefik (solo lo consume el router, 13): la lectura va a
// http://organizacion:8080/graphql desde un contenedor en sv-internal, con el
// mismo token (R252), hasta 13 T3. Deja la empresa B como estaba salvo el
// teléfono (limpiarFlujoE2E). Lee además SV_IMG_BUSYBOX
// (versions.env) y SV_PG_ORGANIZACION_OWNER_PASSWORD.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

// asegurarEmpresaB deja la empresa B de la semilla en la BD del servicio (como
// orgctl, rol _plataforma; idempotente).
func asegurarEmpresaB(t *testing.T) {
	t.Helper()
	plat := conectar(t, "plataforma")
	if _, err := plat.Exec(t.Context(), `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
	    VALUES ($1, '20999999992', 'Empresa B (semilla e2e)', 'Av. Prueba 1', '150101', 'ACTIVA')
	    ON CONFLICT (id) DO NOTHING`, kc.TenantB); err != nil {
		t.Fatal(err)
	}
}

// graphql hace la consulta al subgrafo por la red interna (busybox wget en
// sv-internal; un estado distinto de 200 sale como error de wget). El token y
// la consulta van por el entorno, no en argv.
func graphql(t *testing.T, tok, consulta string, v any) {
	t.Helper()
	cuerpo, _ := json.Marshal(map[string]string{"query": consulta})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "sv-internal", "-e", "TOK", "-e", "Q",
		env(t, "SV_IMG_BUSYBOX", ""), "sh", "-c",
		`wget -q -O - -T 15 --header "Authorization: Bearer $TOK" --header "Content-Type: application/json" `+
			`--post-data "$Q" http://organizacion:8080/graphql`)
	cmd.Env = append(os.Environ(), "TOK="+tok, "Q="+string(cuerpo))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("graphql: %v: %s", err, errb.String())
	}
	var res struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res.Errors) > 0 {
		t.Fatalf("graphql: %s", out.String())
	}
	if err := json.Unmarshal(res.Data, v); err != nil {
		t.Fatalf("graphql: %v: %s", err, out.String())
	}
}

// limpiarFlujoE2E borra de B los usuarios (e2e-flujo-*@prueba.test, también
// los FALLIDO) y establecimientos (E2E-*) sintéticos, incluidos los de corridas
// abortadas: en la BD con el rol _owner (RLS forzada: por tenant) y en el IdP.
func limpiarFlujoE2E(t *testing.T, idp *kc.Keycloak) {
	ctx := context.WithoutCancel(t.Context())
	owner := conectar(t, "owner")
	tx, err := owner.Begin(ctx)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const usu = `SELECT id FROM usuarios_empresa WHERE tenant_id = $1::uuid AND email LIKE 'e2e-flujo-%@prueba.test'`
	for _, q := range []string{
		"SELECT set_config('app.tenant_id', $1, true)",
		"DELETE FROM usuario_establecimientos WHERE tenant_id = $1::uuid AND (usuario_id IN (" + usu + `)
		   OR establecimiento_id IN (SELECT id FROM establecimientos WHERE tenant_id = $1::uuid AND codigo LIKE 'E2E-%'))`,
		"DELETE FROM usuarios_empresa WHERE tenant_id = $1::uuid AND id IN (" + usu + ")",
		"DELETE FROM establecimientos WHERE tenant_id = $1::uuid AND codigo LIKE 'E2E-%'",
	} {
		if _, err := tx.Exec(ctx, q, kc.TenantB.String()); err != nil {
			t.Errorf("limpieza: %v", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Error(err)
	}
	var us []struct{ ID, Email string }
	idp.Admin(t, http.MethodGet, "/users?max=100&search=e2e-flujo-", nil, &us)
	for _, u := range us {
		if strings.HasPrefix(u.Email, "e2e-flujo-") && strings.HasSuffix(u.Email, "@prueba.test") {
			idp.Admin(t, http.MethodDelete, "/users/"+u.ID, nil, nil)
		}
	}
}

func TestE2E_Flujo(t *testing.T) {
	dom := env(t, "SV_DOMINIO", "sisventas.localhost")
	api := "https://app." + dom + "/api/" + svc
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dom+"/realms/sisventas", c)
	asegurarEmpresaB(t)
	limpiarFlujoE2E(t, idp)
	// defer: en t.Cleanup el contexto de la prueba ya está cancelado.
	defer limpiarFlujoE2E(t, idp)

	// 1. Login real (PKCE + TOTP) del empresa-admin de B.
	tok := idp.Token(t, kc.AdminB)
	cab := func(extra map[string]string) map[string]string {
		m := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString()}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// 2. Editar la empresa (If-Match con la versión que da el subgrafo).
	var antes struct {
		EmpresaActual struct {
			RazonSocial, DireccionFiscal string
			Ubigeo                       struct{ Ubigeo string }
			Version                      int
		}
	}
	graphql(t, tok, `{ empresaActual { razonSocial direccionFiscal ubigeo { ubigeo } version } }`, &antes)
	e := antes.EmpresaActual
	telefono := fmt.Sprintf("01-%07d", rand.IntN(10_000_000))
	r := pedir(t, c, http.MethodPut, api+"/empresa", cab(map[string]string{"If-Match": fmt.Sprintf(`"%d"`, e.Version)}),
		fmt.Sprintf(`{"razonSocial":%q,"direccionFiscal":%q,"ubigeo":%q,"telefono":%q}`, e.RazonSocial, e.DireccionFiscal, e.Ubigeo.Ubigeo, telefono))
	if r.estado != http.StatusOK || r.cab.Get("ETag") != fmt.Sprintf(`"%d"`, e.Version+1) {
		t.Fatalf("PUT /empresa = %d %s (ETag %s)", r.estado, r.cuerpo, r.cab.Get("ETag"))
	}

	// 3. Crear un establecimiento.
	sufijo := strings.ToLower(kc.Aleatorio(6))
	codigo, codSunat := "E2E-"+sufijo, fmt.Sprintf("%04d", 1000+rand.IntN(9000))
	r = pedir(t, c, http.MethodPost, api+"/establecimientos", cab(nil), fmt.Sprintf(
		`{"nombre":"Tienda E2E %s","codigo":%q,"codigoSunat":%q,"esPuntoVenta":true,"esAlmacen":false,"direccion":"Jr. E2E 1","ubigeo":"150101"}`,
		sufijo, codigo, codSunat))
	if r.estado != http.StatusCreated {
		t.Fatalf("POST /establecimientos = %d %s", r.estado, r.cuerpo)
	}
	var est struct{ ID string }
	_ = json.Unmarshal(r.cuerpo, &est)

	// 4. Crear un usuario asignado solo a ese establecimiento.
	email := "e2e-flujo-" + sufijo + "@prueba.test"
	r = pedir(t, c, http.MethodPost, api+"/usuarios", cab(nil), fmt.Sprintf(
		`{"email":%q,"nombres":"Vendedor","apellidos":"E2E","roles":["vendedor"],"establecimientos":{"todos":false,"ids":[%q]}}`, email, est.ID))
	var usu struct{ ID string }
	_ = json.Unmarshal(r.cuerpo, &usu)
	if r.estado != http.StatusCreated {
		t.Fatalf("POST /usuarios = %d %s", r.estado, r.cuerpo)
	}

	// 5. Leer todo por GraphQL en una petición.
	var leido struct {
		EmpresaActual struct {
			Telefono string
			Version  int
		}
		Establecimientos []struct{ ID, Codigo, CodigoSunat string }
		UsuarioEmpresa   *struct {
			Email, Estado    string
			Roles            []string
			Establecimientos []struct{ ID string }
		}
	}
	graphql(t, tok, fmt.Sprintf(`{
	  empresaActual { telefono version }
	  establecimientos(activos: true) { id codigo codigoSunat }
	  usuarioEmpresa(id: %q) { email estado roles establecimientos { id } }
	}`, usu.ID), &leido)
	if leido.EmpresaActual.Telefono != telefono || leido.EmpresaActual.Version != e.Version+1 {
		t.Errorf("empresa: %+v, se esperaba teléfono %s y versión %d", leido.EmpresaActual, telefono, e.Version+1)
	}
	hallado := false
	for _, x := range leido.Establecimientos {
		hallado = hallado || (x.ID == est.ID && x.Codigo == codigo && x.CodigoSunat == codSunat)
	}
	if !hallado {
		t.Errorf("el establecimiento %s (%s) no aparece en establecimientos", est.ID, codigo)
	}
	u := leido.UsuarioEmpresa
	if u == nil || u.Email != email || u.Estado != "INVITADO" || len(u.Roles) != 1 || u.Roles[0] != "vendedor" ||
		len(u.Establecimientos) != 1 || u.Establecimientos[0].ID != est.ID {
		t.Errorf("usuarioEmpresa = %+v", u)
	}
}
