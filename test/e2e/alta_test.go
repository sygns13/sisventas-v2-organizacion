//go:build e2e

package e2e_test

// orgctl empresa crear de punta a punta (03-organizacion T9, "Terminado
// cuando"): el job orgctl del compose (perfil orgctl, rol _plataforma,
// svc-organizacion) con la sesión platform-admin por device grant (sv-orgctl)
// que la prueba aprueba como un navegador (usuario plataforma de la semilla,
// con TOTP); el dueño recibe la invitación en Mailpit, pone su contraseña,
// configura TOTP, obtiene un token de la empresa nueva con roles
// [empresa-owner] y opera Configuración (PUT /modulos sin cambios = 200).
// Repetir el comando no duplica nada. Al terminar borra la empresa sintética
// (BD con el rol owner, IdP con la Admin API); al empezar, también las que
// dejaron corridas abortadas (limpiarAltasE2E).
// Requiere la imagen del servicio al día (`task up`) y el realm de identidad
// con sv-orgctl (`task import` en ../identidad).

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

var (
	reDispositivo = regexp.MustCompile(`https://\S+/device\?user_code=\S+`)
	reTOTPInput   = regexp.MustCompile(`<input[^>]*name="totpSecret"[^>]*>`)
	reValorInput  = regexp.MustCompile(`value="([^"]*)"`)
)

// orgctl corre el job del compose; aprobar recibe la URL del dispositivo.
func orgctl(t *testing.T, aprobar func(string) error, args ...string) (int, string) {
	t.Helper()
	base := []string{"compose", "-p", "sisventas-v2-orgctl", "--env-file", "../../../plataforma/versions.env",
		"--env-file", "../../../plataforma/.env", "-f", "../../compose.organizacion.yaml", "--profile", "orgctl",
		"run", "--rm", "-T", "orgctl"}
	return docker(t, aprobar, append(base, args...)...)
}

// orgctlServicio corre /orgctl dentro del contenedor del servicio (usuarios
// reconciliar, snapshots solicitar).
func orgctlServicio(t *testing.T, aprobar func(string) error, args ...string) (int, string) {
	t.Helper()
	return docker(t, aprobar, append([]string{"exec", "sisventas-v2-" + svc + "-1", "/orgctl"}, args...)...)
}

// docker corre el comando y aprueba el device grant cuando aparece la URL.
func docker(t *testing.T, aprobar func(string) error, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errOut strings.Builder
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var salida strings.Builder
	errAprobar := make(chan error, 1)
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		linea := sc.Text()
		salida.WriteString(linea + "\n")
		if u := reDispositivo.FindString(linea); u != "" {
			go func() { errAprobar <- aprobar(u) }()
		}
	}
	_, _ = io.Copy(io.Discard, out)
	err = cmd.Wait()
	select {
	case e := <-errAprobar:
		if e != nil {
			t.Fatalf("aprobar el dispositivo: %v\n%s%s", e, salida.String(), errOut.String())
		}
	default:
	}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		return ee.ExitCode(), salida.String() + errOut.String()
	case err != nil:
		t.Fatalf("orgctl: %v\n%s", err, errOut.String())
	}
	return 0, salida.String() + errOut.String()
}

// aprobarDispositivo: el operador abre la URL, inicia sesión (usuario,
// contraseña, TOTP: lo configura si hace falta) y acepta la concesión.
func aprobarDispositivo(c *http.Client, email, pass string, secreto *string) func(string) error {
	return func(inicio string) error {
		jar, _ := cookiejar.New(nil)
		nav := &http.Client{Transport: c.Transport, Jar: jar, Timeout: c.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		base, _ := url.Parse(inicio)
		absoluta := func(a string) string {
			u, err := base.Parse(desescapar(a))
			if err != nil {
				return a
			}
			return u.String()
		}
		r, err := pedirErr(context.Background(), nav, http.MethodGet, inicio, nil, "")
		for range 15 {
			if err != nil {
				return err
			}
			body := string(r.cuerpo)
			form := func(v url.Values) {
				m := reAccion.FindStringSubmatch(body)
				if m == nil {
					err = fmt.Errorf("formulario sin action (%d)", r.estado)
					return
				}
				kc.Pausa()
				r, err = pedirErr(context.Background(), nav, http.MethodPost, absoluta(m[1]),
					map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, v.Encode())
			}
			switch {
			case r.estado == http.StatusFound || r.estado == http.StatusSeeOther:
				kc.Pausa()
				r, err = pedirErr(context.Background(), nav, http.MethodGet, absoluta(r.cab.Get("Location")), nil, "")
			case r.estado != http.StatusOK:
				return fmt.Errorf("estado %d", r.estado)
			case reTOTPInput.MatchString(body):
				m := reValorInput.FindStringSubmatch(reTOTPInput.FindString(body))
				if m == nil {
					return errors.New("totpSecret sin valor")
				}
				*secreto = m[1]
				form(url.Values{"totp": {kc.TOTP(*secreto, time.Now())}, "totpSecret": {*secreto}, "userLabel": {"e2e"}, "mode": {"manual"}})
			case strings.Contains(body, `id="otp"`):
				form(url.Values{"otp": {kc.TOTP(*secreto, time.Now())}})
			case strings.Contains(body, `name="password"`):
				v := url.Values{"password": {pass}, "credentialId": {""}}
				if strings.Contains(body, `name="username"`) {
					v.Set("username", email)
				}
				form(v)
			case strings.Contains(body, `name="username"`):
				form(url.Values{"username": {email}})
			case strings.Contains(body, `name="accept"`):
				form(url.Values{"accept": {"Yes"}})
			default:
				return nil // página final del dispositivo
			}
		}
		return errors.New("demasiados pasos")
	}
}

// completarInvitacionTOTP: el enlace de la invitación del dueño (R57:
// UPDATE_PASSWORD + CONFIGURE_TOTP; KC pide primero el TOTP). Devuelve el
// secreto TOTP.
func completarInvitacionTOTP(t *testing.T, c *http.Client, enlace, pass string) string {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	nav := &http.Client{Transport: c.Transport, Jar: jar, Timeout: c.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base, _ := url.Parse(enlace)
	abs := func(a string) string {
		u, err := base.Parse(desescapar(a))
		if err != nil {
			t.Fatal(err)
		}
		return u.String()
	}
	kc.Pausa()
	r := pedir(t, nav, http.MethodGet, enlace, nil, "")
	secreto, clave := "", false
	for range 12 {
		body := string(r.cuerpo)
		post := func(v url.Values) {
			m := reAccion.FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("formulario sin action (%d)", r.estado)
			}
			kc.Pausa()
			r = pedir(t, nav, http.MethodPost, abs(m[1]), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, v.Encode())
		}
		switch {
		case r.estado == http.StatusFound || r.estado == http.StatusSeeOther:
			kc.Pausa()
			r = pedir(t, nav, http.MethodGet, abs(r.cab.Get("Location")), nil, "")
		case r.estado != http.StatusOK:
			t.Fatalf("invitación: estado %d", r.estado)
		case reTOTPInput.MatchString(body):
			m := reValorInput.FindStringSubmatch(reTOTPInput.FindString(body))
			if m == nil {
				t.Fatal("totpSecret sin valor")
			}
			secreto = html.UnescapeString(m[1])
			post(url.Values{"totp": {kc.TOTP(secreto, time.Now())}, "totpSecret": {secreto}, "userLabel": {"e2e"}, "mode": {"manual"}})
		case strings.Contains(body, "password-new"):
			post(url.Values{"password-new": {pass}, "password-confirm": {pass}})
			clave = true
		case reSeguir.MatchString(body):
			kc.Pausa()
			r = pedir(t, nav, http.MethodGet, abs(reSeguir.FindStringSubmatch(body)[1]), nil, "")
		default:
			if secreto == "" || !clave {
				t.Fatalf("la invitación del dueño no pidió TOTP y contraseña (totp %v, contraseña %v)", secreto != "", clave)
			}
			return secreto
		}
	}
	t.Fatal("invitación: demasiados pasos")
	return ""
}

// esperarOtraVentanaTOTP duerme hasta la siguiente ventana de 30 s.
func esperarOtraVentanaTOTP() {
	time.Sleep(time.Until(time.Now().Truncate(30 * time.Second).Add(31 * time.Second)))
}

// reE2E: razón social de las empresas sintéticas de esta prueba.
const reE2E = `^E2E 2[0-9]{10} S\.A\.C\.$`

// limpiarAltasE2E borra las empresas sintéticas de esta prueba (razón social
// "E2E <ruc> S.A.C.", RUC 20…): en la BD con el rol owner (dueño de las
// tablas; la RLS forzada obliga a borrar por tenant con app.tenant_id), el
// rol _plataforma no tiene DELETE (solo lee qué borrar); después, en el IdP,
// su organización (alias = tenant) y su dueño (solo emails e2e-owner-*).
// La BD primero: el reconciliador no ve un tenant sin organización.
func limpiarAltasE2E(t *testing.T, idp *kc.Keycloak) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	plat, owner := conectar(t, "plataforma"), conectar(t, "owner")
	filas, err := plat.Query(ctx, `SELECT e.id::text, e.ruc, coalesce(a.detalle->'dueno'->>'email', '')
	    FROM empresas e LEFT JOIN altas_empresa a ON a.ruc = e.ruc
	    WHERE e.razon_social ~ $1 AND e.razon_social = 'E2E ' || e.ruc || ' S.A.C.'`, reE2E)
	if err != nil {
		t.Fatal(err)
	}
	type alta struct{ tid, ruc, email string }
	var altas []alta
	for filas.Next() {
		var a alta
		if err := filas.Scan(&a.tid, &a.ruc, &a.email); err != nil {
			t.Fatal(err)
		}
		altas = append(altas, a)
	}
	if filas.Close(); filas.Err() != nil {
		t.Fatal(filas.Err())
	}
	tablas := []string{"usuario_establecimientos", "usuarios_empresa", "auditoria_configuracion", "tasas_impuesto",
		"modulos_empresa", "preferencias_empresa", "establecimientos", "idempotencia", "inbox", "outbox", "empresas"}
	for _, a := range altas {
		tx, err := owner.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", a.tid); err != nil {
			t.Fatal(err)
		}
		for _, tb := range tablas {
			if _, err := tx.Exec(ctx, "DELETE FROM "+tb+" WHERE tenant_id = $1::uuid", a.tid); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("borrar %s de %s: %v", tb, a.ruc, err)
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM altas_empresa WHERE ruc = $1", a.ruc); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var orgs []struct{ ID, Alias string }
		idp.Admin(t, http.MethodGet, "/organizations?briefRepresentation=false&q=ruc:"+a.ruc, nil, &orgs)
		for _, o := range orgs {
			if o.Alias == a.tid {
				idp.Admin(t, http.MethodDelete, "/organizations/"+o.ID, nil, nil)
			}
		}
		if strings.HasPrefix(a.email, "e2e-owner-") && strings.HasSuffix(a.email, "@prueba.test") {
			var us []struct{ ID string }
			idp.Admin(t, http.MethodGet, "/users?exact=true&email="+url.QueryEscape(a.email), nil, &us)
			for _, u := range us {
				idp.Admin(t, http.MethodDelete, "/users/"+u.ID, nil, nil)
			}
		}
		t.Logf("limpieza: empresa sintética %s borrada (BD e IdP)", a.ruc)
	}
}

func TestE2E_OrgctlEmpresaCrear(t *testing.T) {
	dom := env(t, "SV_DOMINIO", "sisventas.localhost")
	api := "https://app." + dom + "/api/" + svc
	mailpit := "https://mail." + dom
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dom+"/realms/sisventas", c)
	limpiarAltasE2E(t, idp)       // restos de corridas abortadas
	defer limpiarAltasE2E(t, idp) // defer: en t.Cleanup el contexto de la prueba ya está cancelado

	base := fmt.Sprintf("20%08d", 90000000+rand.IntN(9999999)) //nolint:gosec // G404: RUC sintético
	ruc := base + string(peru.DigitoVerificadorRUC(base))
	email := fmt.Sprintf("e2e-owner-%s@prueba.test", strings.ToLower(kc.Aleatorio(6)))
	args := []string{"empresa", "crear", "--ruc", ruc, "--razon-social", "E2E " + ruc + " S.A.C.", "--direccion", "Av. E2E 1",
		"--ubigeo", "150101", "--dueno-email", email, "--dueno-nombres", "Dueño", "--dueno-apellidos", "E2E"}

	// 1. Sin sesión de platform-admin no hay alta: un usuario de empresa aprueba → 1.
	passB := idp.Preparar(t, kc.AdminB)
	var sinUso string
	if code, out := orgctl(t, aprobarDispositivo(c, kc.AdminB, passB, &sinUso), args...); code != 1 ||
		!strings.Contains(out, "platform-admin") {
		t.Fatalf("usuario de empresa: código %d\n%s", code, out)
	}
	var previas []struct{ Alias string }
	idp.Admin(t, http.MethodGet, "/organizations?q=ruc:"+ruc, nil, &previas)
	if len(previas) != 0 {
		t.Fatal("sin sesión de plataforma no debe crear la organización")
	}

	// 2. Datos inválidos: 3 sin pedir sesión.
	malos := slices.Clone(args)
	malos[3] = base + "x"
	if code, out := orgctl(t, func(string) error { return errors.New("no debía pedir sesión") }, malos...); code != 3 {
		t.Fatalf("RUC inválido: código %d\n%s", code, out)
	}

	// 3. Alta como platform-admin (TOTP).
	passP := idp.Preparar(t, kc.Plataforma)
	var secreto string
	code, out := orgctl(t, aprobarDispositivo(c, kc.Plataforma, passP, &secreto), args...)
	if code != 0 || !strings.Contains(out, "alta completada") || !strings.Contains(out, "invitación enviada") {
		t.Fatalf("alta: código %d\n%s", code, out)
	}
	m := regexp.MustCompile(`tenant_id: (\S+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("sin tenant_id en la salida:\n%s", out)
	}
	tid := m[1]

	// 4. El dueño: invitación → contraseña → TOTP → token owner de la empresa nueva.
	enlace := enlaceInvitacion(t, c, mailpit, email)
	pass := "Own-" + kc.Aleatorio(16) + "-9z"
	sesion := idp.NuevaSesion(t)
	sesion.Secreto = completarInvitacionTOTP(t, c, enlace, pass)
	esperarOtraVentanaTOTP() // KC no acepta el mismo código dos veces
	tok, err := sesion.Login(email, pass)
	if err != nil {
		t.Fatalf("login del dueño: %v", err)
	}
	gotTid, roles := rolesDelToken(t, tok)
	if gotTid != tid || !slices.Equal(roles, []string{"empresa-owner"}) {
		t.Fatalf("token del dueño: tenant %s roles %v (quiero %s)", gotTid, roles, tid)
	}
	var creds []struct{ Type string }
	var us []struct{ ID string }
	idp.Admin(t, http.MethodGet, "/users?exact=true&email="+url.QueryEscape(email), nil, &us)
	if len(us) != 1 {
		t.Fatalf("usuarios con %s: %d", email, len(us))
	}
	idp.Admin(t, http.MethodGet, "/users/"+us[0].ID+"/credentials", nil, &creds)
	if !slices.ContainsFunc(creds, func(c struct{ Type string }) bool { return c.Type == "otp" }) {
		t.Fatal("el dueño debe tener TOTP configurado")
	}

	// 5. Configuración: el dueño opera los módulos de su empresa (sin cambios: versión 1).
	r := pedir(t, c, http.MethodPut, api+"/modulos", map[string]string{"Authorization": "Bearer " + tok,
		"Content-Type": "application/json", "If-Match": `"1"`, "Idempotency-Key": kc.Aleatorio(16)},
		`{"inventario":true,"caja":true,"compras":true,"promociones":true,"facturacionElectronica":true}`)
	if r.estado != http.StatusOK || r.cab.Get("ETag") != `"1"` {
		t.Fatalf("PUT /modulos del dueño = %d %s %s", r.estado, r.cab.Get("ETag"), r.cuerpo)
	}

	// 6. Repetir: sin duplicados (otra sesión de plataforma; el TOTP ya está).
	code, out = orgctl(t, aprobarDispositivo(c, kc.Plataforma, passP, &secreto), args...)
	if code != 0 || !strings.Contains(out, "ya estaba dada de alta") {
		t.Fatalf("repetición: código %d\n%s", code, out)
	}
	plat := conectar(t, "plataforma")
	var empresas, usuarios int
	if err := plat.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM empresas WHERE ruc = $1),
	    (SELECT count(*) FROM usuarios_empresa WHERE tenant_id = $2::uuid)`, ruc, tid).Scan(&empresas, &usuarios); err != nil {
		t.Fatal(err)
	}
	var orgs []struct{ Alias string }
	idp.Admin(t, http.MethodGet, "/organizations?q=ruc:"+ruc, nil, &orgs)
	if empresas != 1 || usuarios != 1 || len(orgs) != 1 || orgs[0].Alias != tid {
		t.Fatalf("duplicados: empresas %d, usuarios %d, organizaciones %v", empresas, usuarios, orgs)
	}
}
