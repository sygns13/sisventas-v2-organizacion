package integracion_test

// Integración con Keycloak REAL en Testcontainers (03-organizacion T6):
// Keycloak + Mailpit en una red propia, el realm del repo identidad aplicado
// con keycloak-config-cli y el paso FGAP v2 (realm-fgap/aplicar.js, k6),
// igual que `task identidad:import`. Usa la copia versionada de
// testdata/identidad (task realm:sync, R215), así corre también en la CI. El servicio usa svc-organizacion
// con sus permisos FGAP reales (sin escalamiento, R47).
//
// Imágenes fijadas como en plataforma/versions.env (SV_IMG_* las sobrescribe).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/correo"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/realm"
	"github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"
)

// Copia versionada del realm de identidad (internal/realm).
const dirRealm = "testdata/identidad"

const (
	imgKeycloak  = "quay.io/keycloak/keycloak:26.8.2"
	imgConfigCLI = "adorsys/keycloak-config-cli:6.6.0-26.8.1"
	imgMailpit   = "axllent/mailpit:v1.33.1"
	imgK6        = "grafana/k6:2.4.0"
)

func imagen(env, def string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return def
}

func azar(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// kcPrueba: Keycloak + Mailpit levantados con el realm de identidad.
type kcPrueba struct {
	url, mailpit string
	smtpHost     string
	smtpPort     int
	secreto      string // svc-organizacion (al azar en cada corrida)
	adminUser    string
	adminPass    string
	http         *http.Client
	orgs         map[uuid.UUID]string
}

// ejecutar corre un contenedor de una sola vez y exige salida 0.
func ejecutar(ctx context.Context, t *testing.T, nombre, img string, opts ...testcontainers.ContainerCustomizer) {
	t.Helper()
	c, err := testcontainers.Run(ctx, img, opts...)
	if c != nil {
		t.Cleanup(func() { _ = c.Terminate(context.WithoutCancel(ctx)) })
	}
	if err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	st, err := c.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.ExitCode != 0 {
		logs, _ := c.Logs(ctx)
		b, _ := io.ReadAll(logs)
		t.Fatalf("%s terminó con %d:\n%s", nombre, st.ExitCode, ultimas(string(b), 40))
	}
}

func ultimas(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

func nuevoKeycloak(t *testing.T) *kcPrueba {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	ctx := t.Context()
	k := &kcPrueba{secreto: azar(16), adminUser: "admin", adminPass: azar(12), http: &http.Client{Timeout: 20 * time.Second},
		orgs: map[uuid.UUID]string{}}
	red, err := network.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = red.Remove(context.WithoutCancel(ctx)) })

	mp, err := testcontainers.Run(ctx, imagen("SV_IMG_MAILPIT", imgMailpit),
		network.WithNetwork([]string{"mailpit"}, red),
		testcontainers.WithExposedPorts("8025/tcp", "1025/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/readyz").WithPort("8025/tcp")))
	if mp != nil {
		t.Cleanup(func() { _ = mp.Terminate(context.WithoutCancel(ctx)) })
	}
	if err != nil {
		t.Fatal(err)
	}
	if k.mailpit, err = mp.PortEndpoint(ctx, "8025/tcp", "http"); err != nil {
		t.Fatal(err)
	}
	if k.smtpHost, err = mp.Host(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := mp.MappedPort(ctx, "1025/tcp")
	if err != nil {
		t.Fatal(err)
	}
	k.smtpPort = int(p.Num())

	kc, err := testcontainers.Run(ctx, imagen("SV_IMG_KEYCLOAK", imgKeycloak),
		network.WithNetwork([]string{"keycloak"}, red),
		testcontainers.WithCmd("start-dev"),
		testcontainers.WithEnv(map[string]string{
			"KC_BOOTSTRAP_ADMIN_USERNAME": k.adminUser, "KC_BOOTSTRAP_ADMIN_PASSWORD": k.adminPass,
			"KC_HEALTH_ENABLED": "true", "KC_CACHE": "local",
		}),
		testcontainers.WithExposedPorts("8080/tcp", "9000/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/health/ready").WithPort("9000/tcp").WithStartupTimeout(4*time.Minute)))
	if kc != nil {
		t.Cleanup(func() { _ = kc.Terminate(context.WithoutCancel(ctx)) })
	}
	if err != nil {
		t.Fatal(err)
	}
	if k.url, err = kc.PortEndpoint(ctx, "8080/tcp", "http"); err != nil {
		t.Fatal(err)
	}

	if err := realm.Verificar(dirRealm); err != nil {
		t.Fatal(err)
	}
	identidad, err := filepath.Abs(dirRealm)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"KEYCLOAK_URL": "http://keycloak:8080", "KEYCLOAK_USER": k.adminUser, "KEYCLOAK_PASSWORD": k.adminPass,
		"KEYCLOAK_AVAILABILITYCHECK_ENABLED": "true", "KEYCLOAK_AVAILABILITYCHECK_TIMEOUT": "120s",
		"IMPORT_FILES_LOCATIONS": "/config/*.yaml", "IMPORT_VARSUBSTITUTION_ENABLED": "true",
		"IMPORT_CACHE_ENABLED": "false", "IMPORT_REMOTESTATE_ENABLED": "true",
		"SV_SMTP_HOST": "mailpit", "SV_SMTP_PORT": "1025", "SV_SMTP_FROM": "no-responder@sisventas.test",
		"SV_DOMINIO": "sisventas.localhost", "SV_IDP_MIGRACION_HABILITADO": "false",
		"SV_IDP_CLIENT_ORGANIZACION_SECRET": k.secreto,
	}
	for _, c := range []string{"FACTURACION", "REPORTES", "MIGRACION", "VENTAS", "COMPRAS", "PRECIOS", "INVENTARIO", "CATALOGO"} {
		env["SV_IDP_CLIENT_"+c+"_SECRET"] = azar(16)
	}
	ejecutar(ctx, t, "keycloak-config-cli", imagen("SV_IMG_KC_CONFIG_CLI", imgConfigCLI),
		network.WithNetwork(nil, red),
		testcontainers.WithEnv(env),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			HostFilePath: filepath.Join(identidad, "realm", "sisventas.yaml"), ContainerFilePath: "/config/sisventas.yaml", FileMode: 0o644,
		}),
		testcontainers.WithWaitStrategy(wait.ForExit().WithExitTimeout(5*time.Minute)))
	ejecutar(ctx, t, "realm-fgap (k6)", imagen("SV_IMG_K6", imgK6),
		network.WithNetwork(nil, red),
		testcontainers.WithEnv(map[string]string{
			"KC_ADMIN_URL": "http://keycloak:8080", "SV_IDP_ADMIN_USER": k.adminUser, "SV_IDP_ADMIN_PASSWORD": k.adminPass,
			"K6_NO_USAGE_REPORT": "true",
		}),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			HostFilePath: filepath.Join(identidad, "realm-fgap", "aplicar.js"), ContainerFilePath: "/realm-fgap/aplicar.js", FileMode: 0o644,
		}),
		testcontainers.WithCmd("run", "--quiet", "--summary-mode=disabled", "/realm-fgap/aplicar.js"),
		testcontainers.WithWaitStrategy(wait.ForExit().WithExitTimeout(3*time.Minute)))
	return k
}

// admin: Admin API del realm sisventas con el admin del realm master (solo
// para preparar y verificar; el servicio usa svc-organizacion).
func (k *kcPrueba) admin(t *testing.T, metodo, ruta string, cuerpo, v any) (int, http.Header) {
	t.Helper()
	form := url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {k.adminUser}, "password": {k.adminPass}}
	res, err := k.http.PostForm(k.url+"/realms/master/protocol/openid-connect/token", form)
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(res.Body).Decode(&tok)
	_ = res.Body.Close()
	var b io.Reader
	if cuerpo != nil {
		j, _ := json.Marshal(cuerpo)
		b = bytes.NewReader(j)
	}
	req, _ := http.NewRequestWithContext(t.Context(), metodo, k.url+"/admin/realms/sisventas"+ruta, b)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	res, err = k.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if v != nil {
		_ = json.NewDecoder(res.Body).Decode(v)
	}
	return res.StatusCode, res.Header
}

// organizacion crea la organización del tenant (alias = tenant_id) con los
// grupos rol-<rol> y su rol de sisventas-api (R54), como la semilla/orgctl.
func (k *kcPrueba) organizacion(t *testing.T, tid uuid.UUID, nombre string, roles ...string) {
	t.Helper()
	est, cab := k.admin(t, http.MethodPost, "/organizations", map[string]any{"name": nombre, "alias": tid.String(), "enabled": true}, nil)
	if est != http.StatusCreated {
		t.Fatalf("crear organización: %d", est)
	}
	oid := cab.Get("Location")[strings.LastIndex(cab.Get("Location"), "/")+1:]
	k.orgs[tid] = oid
	var clientes []struct{ ID string }
	k.admin(t, http.MethodGet, "/clients?clientId=sisventas-api", nil, &clientes)
	for _, rol := range roles {
		est, cab := k.admin(t, http.MethodPost, "/organizations/"+oid+"/groups", map[string]string{"name": "rol-" + rol}, nil)
		if est != http.StatusCreated {
			t.Fatalf("grupo rol-%s: %d", rol, est)
		}
		gid := cab.Get("Location")[strings.LastIndex(cab.Get("Location"), "/")+1:]
		var rep map[string]any
		k.admin(t, http.MethodGet, "/clients/"+clientes[0].ID+"/roles/"+rol, nil, &rep)
		if est, _ := k.admin(t, http.MethodPost, "/organizations/"+oid+"/groups/"+gid+"/role-mappings/clients/"+clientes[0].ID,
			[]any{rep}, nil); est != http.StatusNoContent {
			t.Fatalf("rol de rol-%s: %d", rol, est)
		}
	}
}

type usuarioKC struct {
	ID              string              `json:"id"`
	Email           string              `json:"email"`
	Enabled         bool                `json:"enabled"`
	EmailVerified   bool                `json:"emailVerified"`
	Attributes      map[string][]string `json:"attributes"`
	RequiredActions []string            `json:"requiredActions"`
}

func (k *kcPrueba) usuarios(t *testing.T, email string) []usuarioKC {
	t.Helper()
	var us []usuarioKC
	k.admin(t, http.MethodGet, "/users?exact=true&email="+url.QueryEscape(email), nil, &us)
	return us
}

func (k *kcPrueba) usuario(t *testing.T, id string) usuarioKC {
	t.Helper()
	var u usuarioKC
	if est, _ := k.admin(t, http.MethodGet, "/users/"+id, nil, &u); est != http.StatusOK {
		t.Fatalf("usuario %s: %d", id, est)
	}
	return u
}

// gruposDe: nombres de los grupos rol-* del usuario en la organización.
func (k *kcPrueba) gruposDe(t *testing.T, tid uuid.UUID, id string) []string {
	t.Helper()
	var gs []struct{ ID, Name string }
	k.admin(t, http.MethodGet, "/organizations/"+k.orgs[tid]+"/groups", nil, &gs)
	var out []string
	for _, g := range gs {
		var ms []struct{ ID string }
		k.admin(t, http.MethodGet, "/organizations/"+k.orgs[tid]+"/groups/"+g.ID+"/members?max=100", nil, &ms)
		if slices.ContainsFunc(ms, func(m struct{ ID string }) bool { return m.ID == id }) {
			out = append(out, g.Name)
		}
	}
	slices.Sort(out)
	return out
}

func (k *kcPrueba) esMiembro(t *testing.T, tid uuid.UUID, id string) bool {
	t.Helper()
	est, _ := k.admin(t, http.MethodGet, "/organizations/"+k.orgs[tid]+"/members/"+id, nil, nil)
	return est == http.StatusOK
}

type correoMailpit struct {
	Subject string
	Text    string
	HTML    string
}

// correos para email en Mailpit (espera hasta ~15 s a que haya al menos n).
func (k *kcPrueba) correos(t *testing.T, email string, n int) []correoMailpit {
	t.Helper()
	var out []correoMailpit
	for range 30 {
		res, err := k.http.Get(k.mailpit + "/api/v1/search?query=" + url.QueryEscape(`to:"`+email+`"`))
		if err != nil {
			t.Fatal(err)
		}
		var r struct{ Messages []struct{ ID string } }
		_ = json.NewDecoder(res.Body).Decode(&r)
		_ = res.Body.Close()
		if len(r.Messages) >= n {
			out = out[:0]
			for _, m := range r.Messages {
				res, err := k.http.Get(k.mailpit + "/api/v1/message/" + m.ID)
				if err != nil {
					t.Fatal(err)
				}
				var c correoMailpit
				_ = json.NewDecoder(res.Body).Decode(&c)
				_ = res.Body.Close()
				out = append(out, c)
			}
			return out
		}
		time.Sleep(500 * time.Millisecond)
	}
	return out
}

var reKey = regexp.MustCompile(`action-token\?key=([A-Za-z0-9_\-]+\.([A-Za-z0-9_\-]+)\.[A-Za-z0-9_\-]+)`)

// vigenciaEnlace: exp − iat del action token (JWT) del enlace de invitación.
func vigenciaEnlace(t *testing.T, cuerpo string) time.Duration {
	t.Helper()
	m := reKey.FindStringSubmatch(cuerpo)
	if m == nil {
		t.Fatal("sin action token en el correo")
	}
	b, err := base64.RawURLEncoding.DecodeString(m[2])
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ Exp, Iat int64 }
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return time.Duration(c.Exp-c.Iat) * time.Second
}

// fallaEn envuelve el adaptador real y falla en una operación (simula la
// caída del IdP a mitad del alta).
type fallaEn struct {
	aplicacion.IdentidadPort
	op string
}

var errSimulado = errors.New("IdP caído (simulado)")

func (f fallaEn) EnviarInvitacion(ctx context.Context, id string, totp bool) error {
	if f.op == "EnviarInvitacion" {
		return errSimulado
	}
	return f.IdentidadPort.EnviarInvitacion(ctx, id, totp)
}

func (f fallaEn) FijarMfaRequerido(ctx context.Context, id string, v bool) error {
	if f.op == "FijarMfaRequerido" {
		return errSimulado
	}
	return f.IdentidadPort.FijarMfaRequerido(ctx, id, v)
}

func TestKeycloak_Usuarios(t *testing.T) {
	k := nuevoKeycloak(t)
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	todos := []string{"empresa-owner", "empresa-admin", "vendedor", "cajero", "almacenero", "reportes-lectura"}
	k.organizacion(t, tA, "Empresa 0a", todos...)
	k.organizacion(t, tB, "Empresa 0b", "vendedor", "cajero") // sin rol-almacenero

	kcCfg := keycloak.Config{URL: k.url, Realm: "sisventas", ClientID: "svc-organizacion", ClientSecret: k.secreto,
		ClienteSPA: "sisventas-spa", RedirectURI: "https://app.sisventas.localhost/", Timeout: 5 * time.Second,
		VigenciaInvitacion: keycloak.VigenciaInvitacionPredeterminada,
		Intentos:           3, BreakerFallos: 5, BreakerPausa: 30 * time.Second}
	idp, err := keycloak.Nuevo(kcCfg)
	if err != nil {
		t.Fatal(err)
	}
	avisos, err := correo.Nuevo(correo.Config{Host: k.smtpHost, Port: k.smtpPort, From: "no-responder@sisventas.test"},
		"https://app.sisventas.localhost/")
	if err != nil {
		t.Fatal(err)
	}
	a.montar(idp, aplicacion.ConNotificador(avisos))

	sufijo := azar(3)
	email := "vend-" + sufijo + "@prueba.test"

	t.Run("alta de un vendedor con invitación", func(t *testing.T) {
		m := a.crearUsuario(t, a.admin(tA), cuerpoUsuario(email, []string{"vendedor"}, []uuid.UUID{principal(tA)}, "")).
			estado(http.StatusCreated).json()
		id := m["id"].(string)
		u := k.usuario(t, id)
		if u.Email != email || !u.Enabled || u.EmailVerified || len(u.Attributes["creado_por_op"]) != 1 ||
			!slices.Equal(u.Attributes["mfa_requerido"], []string{"false"}) {
			t.Fatalf("usuario en KC %+v", u)
		}
		if !k.esMiembro(t, tA, id) || !slices.Equal(k.gruposDe(t, tA, id), []string{"rol-vendedor"}) {
			t.Fatalf("membresía/grupos: %v", k.gruposDe(t, tA, id))
		}
		cs := k.correos(t, email, 1)
		if len(cs) != 1 || !strings.Contains(cs[0].Text+cs[0].HTML, "login-actions/action-token?key=") {
			t.Fatalf("invitación en Mailpit: %+v", cs)
		}
		if v := vigenciaEnlace(t, cs[0].Text+" "+cs[0].HTML); v != keycloak.VigenciaInvitacionPredeterminada {
			t.Fatalf("vigencia del enlace %s, se esperaba %s (R212)", v, keycloak.VigenciaInvitacionPredeterminada)
		}
		if f, _ := a.leerUsuario(t, id); f.estado != "INVITADO" {
			t.Fatalf("fila %+v", f)
		}
		// Reenviar: otra invitación.
		a.llamar(t, http.MethodPost, "/usuarios/"+id+"/reenviar-invitacion", a.admin(tA), "").estado(http.StatusNoContent)
		if cs := k.correos(t, email, 2); len(cs) != 2 {
			t.Fatalf("reenvío: %d correos", len(cs))
		}
		// Cambio de roles: grupos en KC.
		cambio := `{"nombres":"Ana","apellidos":"Pérez","roles":["cajero","vendedor"],"establecimientos":{"todos":true,"ids":[]}}`
		a.llamar(t, http.MethodPut, "/usuarios/"+id, a.admin(tA), cambio, "If-Match", `"1"`).estado(http.StatusOK)
		if g := k.gruposDe(t, tA, id); !slices.Equal(g, []string{"rol-cajero", "rol-vendedor"}) {
			t.Fatalf("grupos tras modificar: %v", g)
		}
		// Desactivar (solo en A): deshabilitado y sin grupos; activar lo revierte.
		a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", a.admin(tA), "").estado(http.StatusNoContent)
		if u := k.usuario(t, id); u.Enabled || len(k.gruposDe(t, tA, id)) != 0 {
			t.Fatalf("desactivar: %+v %v", u, k.gruposDe(t, tA, id))
		}
		a.llamar(t, http.MethodPost, "/usuarios/"+id+"/activar", a.admin(tA), "").estado(http.StatusNoContent)
		if u := k.usuario(t, id); !u.Enabled || len(k.gruposDe(t, tA, id)) != 2 {
			t.Fatalf("activar: %+v", u)
		}
		if f, _ := a.leerUsuario(t, id); f.estado != "INVITADO" {
			t.Fatalf("activar sin completar la invitación → INVITADO: %+v", f)
		}
		// Restablecer MFA: CONFIGURE_TOTP en las acciones requeridas.
		a.llamar(t, http.MethodPost, "/usuarios/"+id+"/restablecer-mfa", a.admin(tA), "").estado(http.StatusNoContent)
		if u := k.usuario(t, id); !slices.Contains(u.RequiredActions, "CONFIGURE_TOTP") {
			t.Fatalf("restablecer MFA: %v", u.RequiredActions)
		}
	})

	t.Run("R58: usuario existente en otra empresa", func(t *testing.T) {
		id := k.usuarios(t, email)[0].ID
		m := a.crearUsuario(t, a.admin(tB), cuerpoUsuario(email, []string{"vendedor"}, nil, "")).estado(http.StatusCreated).json()
		if m["id"] != id || m["yaRegistradoEnIdp"] != true || len(k.usuarios(t, email)) != 1 {
			t.Fatalf("R58: %v", m)
		}
		if !slices.Equal(k.gruposDe(t, tB, id), []string{"rol-vendedor"}) {
			t.Fatalf("grupos en B: %v", k.gruposDe(t, tB, id))
		}
		cs := k.correos(t, email, 3)
		aviso := slices.ContainsFunc(cs, func(c correoMailpit) bool { return strings.Contains(c.Subject, "Empresa 0b") })
		if !aviso {
			t.Fatalf("aviso de alta (SMTP del servicio): %+v", cs)
		}
		// Desactivar en A con membresía en B: sigue habilitado (decisión de T6).
		a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", a.admin(tA), "").estado(http.StatusNoContent)
		if u := k.usuario(t, id); !u.Enabled || len(k.gruposDe(t, tA, id)) != 0 || len(k.gruposDe(t, tB, id)) != 1 {
			t.Fatalf("multiempresa: %+v", u)
		}
	})

	t.Run("rol sin grupo en la organización → 422", func(t *testing.T) {
		if errs := a.crearUsuario(t, a.admin(tB), cuerpoUsuario("alm-"+sufijo+"@prueba.test", []string{"almacenero"}, nil, "")).
			errores(); errs["roles"] == nil {
			t.Fatalf("%v", errs)
		}
		if len(k.usuarios(t, "alm-"+sufijo+"@prueba.test")) != 0 {
			t.Fatal("no debió crear el usuario en KC")
		}
	})

	t.Run("fallo del IdP tras el alta: sin huérfanos", func(t *testing.T) {
		for _, op := range []string{"EnviarInvitacion", "FijarMfaRequerido"} {
			nuevo := "huerfano-" + strings.ToLower(op) + "-" + sufijo + "@prueba.test"
			a.montar(fallaEn{IdentidadPort: idp, op: op}, aplicacion.ConNotificador(avisos))
			a.crearUsuario(t, a.admin(tA), cuerpoUsuario(nuevo, []string{"cajero"}, nil, "")).estado(http.StatusServiceUnavailable)
			if us := k.usuarios(t, nuevo); len(us) != 0 {
				t.Fatalf("%s: quedó el usuario %s en Keycloak", op, us[0].ID)
			}
			if e := a.estadosPorEmail(t, nuevo); !slices.Equal(e, []string{"FALLIDO"}) {
				t.Fatalf("%s: estados %v", op, e)
			}
			a.montar(idp, aplicacion.ConNotificador(avisos))
			a.crearUsuario(t, a.admin(tA), cuerpoUsuario(nuevo, []string{"cajero"}, nil, "")).estado(http.StatusCreated)
		}
		// Usuario existente (R58): la compensación no lo borra; solo deshace la membresía.
		existente := k.usuarios(t, email)[0].ID
		otro := uuid.MustParse("01938f00-0000-7000-8000-0000000000cc")
		a.exec(t, `INSERT INTO empresas (id, ruc, razon_social, direccion_fiscal, ubigeo, estado)
		           VALUES ($1, '20100000009', 'Empresa cc', 'Av. Luzuriaga 123', '020101', 'ACTIVA')`, otro)
		k.organizacion(t, otro, "Empresa cc", "vendedor")
		a.montar(fallaEn{IdentidadPort: idp, op: "FijarMfaRequerido"}, aplicacion.ConNotificador(avisos))
		a.crearUsuario(t, a.admin(otro), cuerpoUsuario(email, []string{"vendedor"}, nil, "")).estado(http.StatusServiceUnavailable)
		a.montar(idp, aplicacion.ConNotificador(avisos))
		if u := k.usuario(t, existente); !u.Enabled || k.esMiembro(t, otro, existente) || len(k.gruposDe(t, otro, existente)) != 0 {
			t.Fatalf("compensación sobre un existente: %+v", u)
		}
		if !k.esMiembro(t, tB, existente) {
			t.Fatal("no debe tocar sus otras empresas")
		}
	})

	// T7 (design §6.4): cambios hechos a mano en la consola de Keycloak se
	// reflejan en usuarios_empresa y en un evento en un solo ciclo del
	// reconciliador, que lee el IdP con svc-organizacion (FGAP real).
	t.Run("reconciliador: cambios en la consola del IdP", func(t *testing.T) {
		rolCambiado := k.usuarios(t, "huerfano-enviarinvitacion-"+sufijo+"@prueba.test")[0].ID
		deshabilitado := k.usuarios(t, "huerfano-fijarmfarequerido-"+sufijo+"@prueba.test")[0].ID
		grupos := map[string]string{}
		var gs []struct{ ID, Name string }
		k.admin(t, http.MethodGet, "/organizations/"+k.orgs[tA]+"/groups", nil, &gs)
		for _, g := range gs {
			grupos[g.Name] = g.ID
		}
		base := "/organizations/" + k.orgs[tA] + "/groups/"
		if est, _ := k.admin(t, http.MethodPut, base+grupos["rol-vendedor"]+"/members/"+rolCambiado, nil, nil); est != http.StatusNoContent {
			t.Fatalf("agregar al grupo: %d", est)
		}
		if est, _ := k.admin(t, http.MethodDelete, base+grupos["rol-cajero"]+"/members/"+rolCambiado, nil, nil); est != http.StatusNoContent {
			t.Fatalf("quitar del grupo: %d", est)
		}
		var rep map[string]any // representación completa: un PUT parcial borraría datos del perfil
		k.admin(t, http.MethodGet, "/users/"+deshabilitado, nil, &rep)
		rep["enabled"] = false
		if est, _ := k.admin(t, http.MethodPut, "/users/"+deshabilitado, rep, nil); est != http.StatusNoContent {
			t.Fatalf("deshabilitar: %d", est)
		}
		// Alta huérfana (el proceso cayó entre el IdP y la confirmación): creada
		// en KC por op-huerfana y PENDIENTE_IDP desde hace una hora.
		huerfana := "huerfana-" + sufijo + "@prueba.test"
		idHuerfana, err := idp.CrearUsuario(t.Context(), aplicacion.UsuarioIdP{Email: huerfana, Nombres: "H", Apellidos: "F", Op: "op-huerfana"})
		if err != nil {
			t.Fatal(err)
		}
		a.exec(t, `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, estado, actualizado_en)
		           VALUES ('op-huerfana', $1, $2, 'H', 'F', ARRAY['vendedor'], 'PENDIENTE_IDP', now() - interval '1 hour')`, tA, huerfana)
		antes := len(a.eventos(t))

		repo := pg.NuevoRepositorio(a.app)
		r, err := reconciliador.Nuevo(aplicacion.NuevoServicio(repo, idp), repo.ConBloqueo)
		if err != nil {
			t.Fatal(err)
		}
		reporte, ok, err := r.Ciclo(t.Context(), nil)
		if err != nil || !ok {
			t.Fatalf("ciclo: ok=%v err=%v", ok, err)
		}
		for _, d := range reporte.SinResolver {
			if d.Tipo != aplicacion.EmpresaSinOwner { // los tenants de la prueba no tienen owner
				t.Errorf("diferencia sin resolver inesperada: %+v", d)
			}
		}
		if reporte.Tenants != 3 || reporte.Usuarios != 2 || reporte.Corregidos["roles"] != 1 || reporte.Corregidos["estado"] != 1 ||
			reporte.Corregidos[aplicacion.AltaFallida] != 1 {
			t.Fatalf("reporte %+v", reporte)
		}
		if est, _ := k.admin(t, http.MethodGet, "/users/"+idHuerfana, nil, nil); est != http.StatusNotFound {
			t.Fatalf("el usuario de la alta huérfana sigue en KC: %d", est)
		}
		if e := a.estadosPorEmail(t, huerfana); !slices.Equal(e, []string{"FALLIDO"}) {
			t.Fatalf("alta huérfana: %v", e)
		}
		if f, _ := a.leerUsuario(t, rolCambiado); !slices.Equal(f.roles, []string{"vendedor"}) || f.estado != "INVITADO" {
			t.Fatalf("roles copiados del IdP: %+v", f)
		}
		if f, _ := a.leerUsuario(t, deshabilitado); f.estado != "INACTIVO" || !slices.Equal(f.roles, []string{"cajero"}) {
			t.Fatalf("deshabilitado en el IdP → INACTIVO: %+v", f)
		}
		evs := a.eventos(t)[antes:]
		tipos := map[string]string{}
		for _, e := range evs {
			tipos[e.agregado] = e.tipo
		}
		if len(evs) != 2 || tipos[rolCambiado] != aplicacion.TipoUsuarioEmpresaActualizado ||
			tipos[deshabilitado] != aplicacion.TipoUsuarioEmpresaDesactivado {
			t.Fatalf("eventos %+v", evs)
		}
		if aud := a.auditoria(t, tA, "usuario"); !slices.Contains(aud, aplicacion.AccionReconciliar) {
			t.Fatalf("auditoría %v", aud)
		}
		// Segundo ciclo: nada que corregir.
		if rep, _, err := r.Ciclo(t.Context(), nil); err != nil || rep.Usuarios != 0 || len(a.eventos(t)) != antes+2 {
			t.Fatalf("segundo ciclo: %v %+v", err, rep)
		}
	})
}
