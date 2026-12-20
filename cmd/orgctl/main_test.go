package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// entornoPrueba: sesión y casos de uso falsos que registran lo recibido.
type entornoPrueba struct {
	errSesion   error
	sesiones    int
	altaRes     aplicacion.ResultadoAlta
	altaErr     error
	altas       []dominio.SolicitudAlta
	actor       string
	repRes      aplicacion.Reporte
	repOK       bool
	repErr      error
	repTenants  []uuid.UUID
	reconcilios int
	snapN       int
	snapErr     error
	snapTenants []uuid.UUID
	snapshots   int
}

func (p *entornoPrueba) entorno() entorno {
	return entorno{
		autenticar: func(_ context.Context, out io.Writer) (auth.Principal, error) {
			p.sesiones++
			_, _ = fmt.Fprintln(out, "abra https://auth/device?user_code=X")
			if p.errSesion != nil {
				return auth.Principal{}, p.errSesion
			}
			return auth.Principal{Sub: "plat-1", Roles: []string{auth.RolPlataforma}}, nil
		},
		alta: func(_ context.Context, actor string, s dominio.SolicitudAlta) (aplicacion.ResultadoAlta, error) {
			p.actor = actor
			p.altas = append(p.altas, s)
			return p.altaRes, p.altaErr
		},
		reconciliar: func(_ context.Context, ts []uuid.UUID) (aplicacion.Reporte, bool, error) {
			p.reconcilios++
			p.repTenants = ts
			return p.repRes, p.repOK, p.repErr
		},
		snapshots: func(_ context.Context, ts []uuid.UUID) (int, error) {
			p.snapshots++
			p.snapTenants = ts
			return p.snapN, p.snapErr
		},
	}
}

func correr(p *entornoPrueba, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	c := ejecutar(context.Background(), args, &out, &errOut, p.entorno())
	return c, out.String(), errOut.String()
}

var argsAlta = []string{"empresa", "crear", "--ruc", "20131312955", "--razon-social", "Comercial S.A.C.",
	"--direccion", "Av. Uno 1", "--ubigeo", "150101", "--dueno-email", "dueno@prueba.test",
	"--dueno-nombres", "Ana", "--dueno-apellidos", "Pérez", "--nombre-comercial", "Comercial", "--telefono", " "}

func TestUso(t *testing.T) {
	for _, args := range [][]string{nil, {"usuarios"}, {"empresa"}, {"empresa", "borrar"},
		{"usuarios", "reconciliar", "-tenant", "x"}, {"empresa", "crear", "--no-existe"}, {"empresa", "crear", "sobra"},
		{"snapshots"}, {"snapshots", "solicitar", "-tenant", "x"}, {"snapshots", "solicitar", "sobra"}} {
		p := &entornoPrueba{}
		if c, _, errOut := correr(p, args...); c != salidaError || errOut == "" || p.sesiones != 0 {
			t.Errorf("%v: código %d, stderr %q, sesiones %d", args, c, errOut, p.sesiones)
		}
	}
}

func TestEmpresaCrear(t *testing.T) {
	tid := uuid.New()
	p := &entornoPrueba{altaRes: aplicacion.ResultadoAlta{TenantID: tid, KcOrgID: "kc-1", DuenoID: "u-1"}}
	c, out, errOut := correr(p, argsAlta...)
	if c != salidaOK {
		t.Fatalf("código %d: %s", c, errOut)
	}
	if p.sesiones != 1 || p.actor != "plat-1" || len(p.altas) != 1 {
		t.Fatalf("sesiones %d, actor %q, altas %d", p.sesiones, p.actor, len(p.altas))
	}
	s := p.altas[0]
	if s.RUC != "20131312955" || s.RazonSocial != "Comercial S.A.C." || s.Ubigeo != "150101" || s.Dueno.Apellidos != "Pérez" ||
		s.NombreComercial == nil || *s.NombreComercial != "Comercial" || s.Telefono != nil || s.Email != nil {
		t.Fatalf("solicitud = %+v", s)
	}
	for _, want := range []string{"user_code", "sesión platform-admin: plat-1", "alta completada", "tenant_id: " + tid.String(),
		"organización IdP: kc-1", "invitación enviada"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en\n%s", want, out)
		}
	}
}

func TestEmpresaCrear_Resultados(t *testing.T) {
	casos := map[string]struct {
		res  aplicacion.ResultadoAlta
		want []string
	}{
		"ya completa":         {aplicacion.ResultadoAlta{YaCompleta: true}, []string{"ya estaba dada de alta"}},
		"reanudada":           {aplicacion.ResultadoAlta{Reanudada: true, PasoInicio: "ORG_IDP"}, []string{"reanudada desde el paso ORG_IDP"}},
		"dueño existente":     {aplicacion.ResultadoAlta{DuenoYaRegistrado: true}, []string{"ya tenía cuenta"}},
		"organización previa": {aplicacion.ResultadoAlta{OrganizacionPrevia: true}, []string{"task empresa:agregar"}},
	}
	for nombre, c := range casos {
		p := &entornoPrueba{altaRes: c.res}
		code, out, _ := correr(p, argsAlta...)
		for _, w := range c.want {
			if code != salidaOK || !strings.Contains(out, w) {
				t.Errorf("%s: código %d, falta %q en\n%s", nombre, code, w, out)
			}
		}
	}
}

func TestEmpresaCrear_Invalida(t *testing.T) {
	p := &entornoPrueba{}
	args := append([]string{}, argsAlta...)
	args[3] = "20131312954" // dígito verificador
	c, _, errOut := correr(p, args...)
	if c != salidaInvalido || !strings.Contains(errOut, "--ruc: El dígito verificador no es válido.") {
		t.Fatalf("código %d: %s", c, errOut)
	}
	if p.sesiones != 0 || len(p.altas) != 0 {
		t.Fatal("datos inválidos: ni sesión ni alta")
	}
	// Validación que solo ve el caso de uso (ubigeo inexistente).
	p = &entornoPrueba{altaErr: dominio.Validacion("ubigeo", "No existe en el catálogo de ubigeo.")}
	if c, _, errOut := correr(p, argsAlta...); c != salidaInvalido || !strings.Contains(errOut, "--ubigeo: No existe") {
		t.Fatalf("código %d: %s", c, errOut)
	}
}

func TestEmpresaCrear_Errores(t *testing.T) {
	casos := map[string]struct {
		p        *entornoPrueba
		codigo   int
		want     string
		reanudar bool
	}{
		"sin sesión":     {&entornoPrueba{errSesion: errSesion}, salidaError, "sesión platform-admin", false},
		"ocupado":        {&entornoPrueba{altaErr: aplicacion.ErrAltaOcupada}, salidaOcupado, "otra ejecución", false},
		"IdP caído":      {&entornoPrueba{altaErr: fmt.Errorf("alta: %w", aplicacion.ErrIdentidad)}, salidaError, "proveedor de identidad", true},
		"empresa previa": {&entornoPrueba{altaErr: aplicacion.ErrEmpresaExistente}, salidaError, "fuera de orgctl", false},
		"otro dueño":     {&entornoPrueba{altaErr: aplicacion.ErrAltaDistinta}, salidaError, "otro dueño", false},
	}
	for nombre, c := range casos {
		code, _, errOut := correr(c.p, argsAlta...)
		if code != c.codigo || !strings.Contains(errOut, c.want) || strings.Contains(errOut, "reanuda") != c.reanudar {
			t.Errorf("%s: código %d, stderr %q", nombre, code, errOut)
		}
	}
}

var errSesion = errors.New("access_denied")

func TestUsuariosReconciliar(t *testing.T) {
	tid := uuid.New()
	p := &entornoPrueba{repOK: true, repRes: aplicacion.Reporte{Tenants: 1}}
	c, out, _ := correr(p, "usuarios", "reconciliar", "-tenant", tid.String())
	if c != salidaOK || p.sesiones != 1 || p.reconcilios != 1 || len(p.repTenants) != 1 || p.repTenants[0] != tid ||
		!strings.Contains(out, "tenants: 1") {
		t.Fatalf("código %d, %+v\n%s", c, p, out)
	}
	if c, _, _ := correr(&entornoPrueba{repOK: false}, "usuarios", "reconciliar"); c != salidaOcupado {
		t.Fatalf("bloqueo ocupado: %d", c)
	}
	if c, _, _ := correr(&entornoPrueba{repErr: errors.New("x")}, "usuarios", "reconciliar"); c != salidaError {
		t.Fatalf("error: %d", c)
	}
	p = &entornoPrueba{errSesion: errSesion}
	if c, _, _ := correr(p, "usuarios", "reconciliar"); c != salidaError || p.reconcilios != 0 {
		t.Fatalf("sin sesión no reconcilia: %d", c)
	}
}

func TestSnapshotsSolicitar(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	p := &entornoPrueba{snapN: 2}
	c, out, _ := correr(p, "snapshots", "solicitar", "-tenant", a.String(), "-tenant", b.String())
	if c != salidaOK || p.sesiones != 1 || p.snapshots != 1 || len(p.snapTenants) != 2 || p.snapTenants[1] != b ||
		!strings.Contains(out, "snapshots encolados: 2") {
		t.Fatalf("código %d, %+v\n%s", c, p, out)
	}
	p = &entornoPrueba{snapN: 5}
	if c, out, _ := correr(p, "snapshots", "solicitar"); c != salidaOK || p.snapTenants != nil || !strings.Contains(out, ": 5") {
		t.Fatalf("todos: código %d, tenants %v\n%s", c, p.snapTenants, out)
	}
	p = &entornoPrueba{snapErr: fmt.Errorf("tenant %s: %w", a, dominio.ErrNoEncontrado)}
	if c, _, errOut := correr(p, "snapshots", "solicitar", "-tenant", a.String()); c != salidaInvalido ||
		!strings.Contains(errOut, "ninguno") {
		t.Fatalf("tenant inexistente: %d %s", c, errOut)
	}
	p = &entornoPrueba{snapN: 1, snapErr: errors.New("x")}
	if c, _, errOut := correr(p, "snapshots", "solicitar"); c != salidaError || !strings.Contains(errOut, "encolados antes del error: 1") {
		t.Fatalf("error: %d %s", c, errOut)
	}
	p = &entornoPrueba{errSesion: errSesion}
	if c, _, _ := correr(p, "snapshots", "solicitar"); c != salidaError || p.snapshots != 0 {
		t.Fatalf("sin sesión no encola: %d", c)
	}
}

func TestImprimir(t *testing.T) {
	var b bytes.Buffer
	tid := uuid.New()
	_ = imprimir(&b, aplicacion.Reporte{Tenants: 2, Usuarios: 1, Corregidos: map[string]int{"roles": 1},
		SinResolver: []aplicacion.Diferencia{{Tenant: tid, Usuario: "u1", Tipo: aplicacion.MiembroSinPerfil}}})
	s := b.String()
	for _, want := range []string{"tenants: 2", "usuarios corregidos: 1", "  roles: 1", "sin resolver: 1", "tenant=" + tid.String(), "tipo=miembro_sin_perfil"} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %q en\n%s", want, s)
		}
	}
}
