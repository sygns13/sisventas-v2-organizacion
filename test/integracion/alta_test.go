package integracion_test

// orgctl empresa crear (03-organizacion T9; H-ORG-02, design §6.1) con
// Keycloak REAL (realm de identidad + FGAP de svc-organizacion) y
// PostgreSQL con el rol organizacion_plataforma, como corre la CLI. Fallos
// inyectados en cada paso (IdP y BD) y reanudación sin duplicados; corte
// tras crear la organización; organización previa de task empresa:agregar
// (R159); dueño ya registrado (R58); dos ejecuciones a la vez. Cada evento
// del outbox valida contra su JSON Schema (verificarEventos).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/correo"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// rucValido: RUC 20 + n (8 dígitos) + dígito verificador (libs-go/peru).
func rucValido(n int) string {
	base := fmt.Sprintf("20%08d", n)
	return base + string(peru.DigitoVerificadorRUC(base))
}

// fallaAltaIdP: el adaptador real con una operación que falla. despues:
// la operación se hace en el IdP y luego se informa el error (respuesta
// perdida o proceso cortado justo después).
type fallaAltaIdP struct {
	aplicacion.IdentidadAlta
	op      string
	despues bool
}

func (f fallaAltaIdP) falla(op string) bool { return f.op == op }

func (f fallaAltaIdP) OrganizacionPorRUC(ctx context.Context, ruc string) (aplicacion.OrganizacionIdP, error) {
	if f.falla("OrganizacionPorRUC") {
		return aplicacion.OrganizacionIdP{}, errSimulado
	}
	return f.IdentidadAlta.OrganizacionPorRUC(ctx, ruc)
}

func (f fallaAltaIdP) CrearOrganizacion(ctx context.Context, o aplicacion.OrganizacionIdP, mfa bool) (string, error) {
	if f.falla("CrearOrganizacion") {
		if f.despues {
			_, _ = f.IdentidadAlta.CrearOrganizacion(ctx, o, mfa)
		}
		return "", errSimulado
	}
	return f.IdentidadAlta.CrearOrganizacion(ctx, o, mfa)
}

func (f fallaAltaIdP) AsegurarGruposRol(ctx context.Context, tid uuid.UUID, roles []string) error {
	if f.falla("AsegurarGruposRol") {
		if f.despues { // corte a mitad: solo algunos grupos
			_ = f.IdentidadAlta.AsegurarGruposRol(ctx, tid, roles[:2])
		}
		return errSimulado
	}
	return f.IdentidadAlta.AsegurarGruposRol(ctx, tid, roles)
}

func (f fallaAltaIdP) CrearUsuario(ctx context.Context, u aplicacion.UsuarioIdP) (string, error) {
	if f.falla("CrearUsuario") {
		if f.despues {
			_, _ = f.IdentidadAlta.CrearUsuario(ctx, u)
		}
		return "", errSimulado
	}
	return f.IdentidadAlta.CrearUsuario(ctx, u)
}

func (f fallaAltaIdP) CambiarRoles(ctx context.Context, tid uuid.UUID, id string, agregar, quitar []string) error {
	if f.falla("CambiarRoles") {
		return errSimulado
	}
	return f.IdentidadAlta.CambiarRoles(ctx, tid, id, agregar, quitar)
}

func (f fallaAltaIdP) EnviarInvitacion(ctx context.Context, id string, totp bool) error {
	if f.falla("EnviarInvitacion") {
		return errSimulado
	}
	return f.IdentidadAlta.EnviarInvitacion(ctx, id, totp)
}

// fallaAltaBD: el repositorio real con una escritura que falla (la tx se
// deshace entera).
type fallaAltaBD struct {
	*pg.Alta
	op string
}

func (r fallaAltaBD) EnTx(ctx context.Context, tid uuid.UUID, fn func(aplicacion.TxAlta) error) error {
	return r.Alta.EnTx(ctx, tid, func(tx aplicacion.TxAlta) error { return fn(txFalla{TxAlta: tx, op: r.op}) })
}

type txFalla struct {
	aplicacion.TxAlta
	op string
}

func (t txFalla) InsertarTasa(ctx context.Context, ta dominio.TasaImpuesto, actor string) error {
	if t.op == "InsertarTasa" {
		return errSimulado
	}
	return t.TxAlta.InsertarTasa(ctx, ta, actor)
}

func (t txFalla) FijarOrganizacion(ctx context.Context, id uuid.UUID, kc string) error {
	if t.op == "FijarOrganizacion" {
		return errSimulado
	}
	return t.TxAlta.FijarOrganizacion(ctx, id, kc)
}

func (t txFalla) GuardarAvance(ctx context.Context, a aplicacion.AvanceAlta) error {
	if t.op == "Avance:"+a.Paso {
		return errSimulado
	}
	return t.TxAlta.GuardarAvance(ctx, a)
}

func (t txFalla) InsertarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error {
	if t.op == "InsertarUsuario" {
		return errSimulado
	}
	return t.TxAlta.InsertarUsuario(ctx, u, actor)
}

type entornoAlta struct {
	a      *api
	k      *kcPrueba
	idp    *keycloak.Cliente
	repo   *pg.Alta
	avisos aplicacion.Notificador
}

func (e entornoAlta) alta(idp aplicacion.IdentidadAlta, repo aplicacion.RepositorioAlta) *aplicacion.Alta {
	return aplicacion.NuevaAlta(repo, idp, aplicacion.ConNotificador(e.avisos))
}

func solicitudAlta(ruc, email string) dominio.SolicitudAlta {
	return dominio.SolicitudAlta{RUC: ruc, RazonSocial: "Empresa " + ruc + " S.A.C.", DireccionFiscal: "Jr. Prueba 456",
		Ubigeo: "150101", Dueno: dominio.DuenoAlta{Email: email, Nombres: "Dueño", Apellidos: "Prueba " + ruc[6:]}}
}

// orgsConRUC: organizaciones del realm con ese ruc (admin).
func (k *kcPrueba) orgsConRUC(t *testing.T, ruc string) []orgKC {
	t.Helper()
	var os []orgKC
	k.admin(t, http.MethodGet, "/organizations?briefRepresentation=false&max=1000", nil, &os)
	return slices.DeleteFunc(os, func(o orgKC) bool { return !slices.Contains(o.Attributes["ruc"], ruc) })
}

type orgKC struct {
	ID         string              `json:"id"`
	Alias      string              `json:"alias"`
	Name       string              `json:"name"`
	Attributes map[string][]string `json:"attributes"`
}

// gruposConRol: nombre del grupo → roles de sisventas-api que da.
func (k *kcPrueba) gruposConRol(t *testing.T, org string) map[string][]string {
	t.Helper()
	var gs []struct{ ID, Name string }
	k.admin(t, http.MethodGet, "/organizations/"+org+"/groups?max=100", nil, &gs)
	var cs []struct{ ID string }
	k.admin(t, http.MethodGet, "/clients?clientId=sisventas-api", nil, &cs)
	out := map[string][]string{}
	for _, g := range gs {
		var rs []struct{ Name string }
		k.admin(t, http.MethodGet, "/organizations/"+org+"/groups/"+g.ID+"/role-mappings/clients/"+cs[0].ID, nil, &rs)
		for _, r := range rs {
			out[g.Name] = append(out[g.Name], r.Name)
		}
		if out[g.Name] == nil {
			out[g.Name] = []string{}
		}
	}
	return out
}

// verificarAlta: el estado final de un alta, sin duplicados en el IdP ni en
// la BD; lo lee el servicio (rol _app, RLS) como estado del tenant.
func (e entornoAlta) verificarAlta(t *testing.T, res aplicacion.ResultadoAlta, s dominio.SolicitudAlta, invitaciones int) {
	t.Helper()
	k, a := e.k, e.a
	orgs := k.orgsConRUC(t, s.RUC)
	if len(orgs) != 1 || orgs[0].Alias != res.TenantID.String() || orgs[0].ID != res.KcOrgID {
		t.Fatalf("organizaciones con ruc %s: %+v (resultado %+v)", s.RUC, orgs, res)
	}
	k.orgs[res.TenantID] = orgs[0].ID
	grupos := k.gruposConRol(t, orgs[0].ID)
	if len(grupos) != len(dominio.RolesEmpresa) {
		t.Fatalf("grupos = %v", grupos)
	}
	for _, rol := range dominio.RolesEmpresa {
		if !slices.Equal(grupos["rol-"+rol], []string{rol}) {
			t.Fatalf("grupo rol-%s con roles %v", rol, grupos["rol-"+rol])
		}
	}
	us := k.usuarios(t, s.Dueno.Email)
	if len(us) != 1 || us[0].ID != res.DuenoID {
		t.Fatalf("usuarios con %s: %+v", s.Dueno.Email, us)
	}
	if !slices.Equal(us[0].Attributes["mfa_requerido"], []string{"true"}) {
		t.Fatalf("mfa_requerido = %v", us[0].Attributes["mfa_requerido"])
	}
	if g := k.gruposDe(t, res.TenantID, res.DuenoID); !slices.Equal(g, []string{"rol-empresa-owner"}) || !k.esMiembro(t, res.TenantID, res.DuenoID) {
		t.Fatalf("dueño: miembro %v, grupos %v", k.esMiembro(t, res.TenantID, res.DuenoID), g)
	}
	if invitaciones >= 0 {
		cs := k.correos(t, s.Dueno.Email, invitaciones)
		n := 0
		for _, c := range cs {
			if strings.Contains(c.Text+c.HTML, "action-token") {
				n++
			}
		}
		if n != invitaciones {
			t.Fatalf("invitaciones a %s: %d; quiero %d", s.Dueno.Email, n, invitaciones)
		}
	}

	var paso, estado, kc string
	if err := a.plat.QueryRow(t.Context(), `SELECT a.paso, a.estado, e.kc_org_id FROM altas_empresa a JOIN empresas e ON e.ruc = a.ruc WHERE a.ruc = $1`,
		s.RUC).Scan(&paso, &estado, &kc); err != nil {
		t.Fatal(err)
	}
	if paso != dominio.PasoCompleta || estado != dominio.AltaCompletada || kc != res.KcOrgID {
		t.Fatalf("altas_empresa %s/%s, kc_org_id %q", paso, estado, kc)
	}
	// Eventos del tenant: uno de cada tipo.
	var tipos []string
	for _, ev := range a.eventos(t) {
		if ev.tenant == res.TenantID {
			tipos = append(tipos, strings.TrimSuffix(strings.TrimPrefix(ev.tipo, "pe.sisventas.organizacion."), ".v1"))
		}
	}
	slices.Sort(tipos)
	if want := []string{"ConfiguracionEmpresaActualizada", "EmpresaRegistrada", "EstablecimientoActualizado",
		"ModulosEmpresaActualizados", "TasasImpuestoActualizadas", "UsuarioEmpresaRegistrado"}; !slices.Equal(tipos, want) {
		t.Fatalf("eventos del tenant = %v", tipos)
	}
	// El servicio (organizacion_app, RLS) ve la empresa operativa.
	est, err := aplicacion.NuevoServicio(pg.NuevoRepositorio(a.app), e.idp).ObtenerEstadoTenant(tenant.With(t.Context(), res.TenantID))
	if err != nil {
		t.Fatal(err)
	}
	if est.Empresa.RUC != s.RUC || len(est.Establecimientos) != 1 || est.Establecimientos[0].CodigoSunat != "0000" ||
		len(est.Tasas) != 1 || est.Tasas[0].Porcentaje.String() != "18.00" || !est.Modulos.Inventario ||
		!est.Preferencias.MfaObligatorioAdmins || len(est.Usuarios) != 1 || est.Usuarios[0].ID != res.DuenoID ||
		!slices.Equal(est.Usuarios[0].Roles, []string{dominio.RolOwner}) {
		t.Fatalf("estado del tenant = %+v", est)
	}
}

func TestAlta_Keycloak(t *testing.T) {
	k := nuevoKeycloak(t)
	a := nuevaAPI(t)
	idp, err := keycloak.Nuevo(keycloak.Config{URL: k.url, Realm: "sisventas", ClientID: "svc-organizacion", ClientSecret: k.secreto,
		ClienteSPA: "sisventas-spa", RedirectURI: "https://app.sisventas.localhost/", Timeout: 5 * time.Second,
		Intentos: 3, BreakerFallos: 50, BreakerPausa: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	avisos, err := correo.Nuevo(correo.Config{Host: k.smtpHost, Port: k.smtpPort, From: "no-responder@sisventas.test"},
		"https://app.sisventas.localhost/")
	if err != nil {
		t.Fatal(err)
	}
	e := entornoAlta{a: a, k: k, idp: idp, repo: pg.NuevaAlta(a.plat), avisos: avisos}
	sufijo := azar(3)
	n := 0
	siguiente := func() (string, string) {
		n++
		return rucValido(31000000 + n), fmt.Sprintf("dueno-%d-%s@prueba.test", n, sufijo)
	}

	t.Run("alta completa e idempotente", func(t *testing.T) {
		ruc, email := siguiente()
		s := solicitudAlta(ruc, email)
		res, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s)
		if err != nil {
			t.Fatal(err)
		}
		e.verificarAlta(t, res, s, 1)
		org := k.orgsConRUC(t, ruc)[0]
		if org.Name != s.RazonSocial || !slices.Equal(org.Attributes["mfa_obligatorio_admins"], []string{"true"}) {
			t.Fatalf("organización = %+v", org)
		}
		u := k.usuarios(t, email)[0]
		if u.Attributes["creado_por_op"] == nil || u.EmailVerified {
			t.Fatalf("dueño = %+v", u)
		}
		eventos := len(a.eventos(t))
		res2, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-2", s)
		if err != nil || !res2.YaCompleta || res2.TenantID != res.TenantID {
			t.Fatalf("repetición: %+v, %v", res2, err)
		}
		if len(a.eventos(t)) != eventos {
			t.Fatal("repetir no publica")
		}
		e.verificarAlta(t, res, s, 1)
	})

	t.Run("fallos inyectados en cada paso y reanudación", func(t *testing.T) {
		casos := []struct {
			nombre, idp, bd string
			despues         bool
			invitaciones    int
		}{
			{"IdP: organización por ruc", "OrganizacionPorRUC", "", false, 1},
			{"BD: tx de datos (rollback)", "", "InsertarTasa", false, 1},
			{"IdP: crear organización", "CrearOrganizacion", "", false, 1},
			{"IdP: organización creada, respuesta perdida", "CrearOrganizacion", "", true, 1},
			{"corte tras crear la organización (kc_org_id sin guardar)", "", "FijarOrganizacion", false, 1},
			{"IdP: grupos a medias", "AsegurarGruposRol", "", true, 1},
			{"IdP: crear dueño", "CrearUsuario", "", false, 1},
			{"IdP: dueño creado, respuesta perdida", "CrearUsuario", "", true, 1},
			{"IdP: rol owner", "CambiarRoles", "", false, 1},
			{"corte tras crear el dueño", "", "Avance:" + dominio.PasoDuenoIdP, false, 1},
			{"IdP: invitación", "EnviarInvitacion", "", false, 1},
			{"corte tras enviar la invitación (se reenvía)", "", "Avance:" + dominio.PasoInvitado, false, 2},
			{"BD: usuarios_empresa", "", "InsertarUsuario", false, 1},
		}
		for _, c := range casos {
			t.Run(c.nombre, func(t *testing.T) {
				ruc, email := siguiente()
				s := solicitudAlta(ruc, email)
				var fidp aplicacion.IdentidadAlta = idp
				var frepo aplicacion.RepositorioAlta = e.repo
				if c.idp != "" {
					fidp = fallaAltaIdP{IdentidadAlta: idp, op: c.idp, despues: c.despues}
				}
				if c.bd != "" {
					frepo = fallaAltaBD{Alta: e.repo, op: c.bd}
				}
				if _, err := e.alta(fidp, frepo).Crear(t.Context(), "plat-1", s); !errors.Is(err, errSimulado) {
					t.Fatalf("primer intento: %v", err)
				}
				res, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s)
				if err != nil {
					t.Fatal(err)
				}
				e.verificarAlta(t, res, s, c.invitaciones)
			})
		}
	})

	t.Run("organización previa de task empresa:agregar (R159)", func(t *testing.T) {
		ruc, email := siguiente()
		previo := uuid.Must(uuid.NewV7())
		est, cab := k.admin(t, http.MethodPost, "/organizations", map[string]any{"name": "Previa " + ruc, "alias": previo.String(),
			"enabled": true, "attributes": map[string][]string{"ruc": {ruc}, "mfa_obligatorio_admins": {"true"}}}, nil)
		if est != http.StatusCreated {
			t.Fatalf("organización previa: %d", est)
		}
		oid := cab.Get("Location")[strings.LastIndex(cab.Get("Location"), "/")+1:]
		k.orgs[previo] = oid
		if est, _ := k.admin(t, http.MethodPost, "/organizations/"+oid+"/groups", map[string]string{"name": "rol-empresa-owner"}, nil); est != http.StatusCreated {
			t.Fatalf("grupo previo: %d", est)
		}
		s := solicitudAlta(ruc, email)
		res, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s)
		if err != nil {
			t.Fatal(err)
		}
		if res.TenantID != previo || !res.OrganizacionPrevia || res.KcOrgID != oid {
			t.Fatalf("resultado = %+v", res)
		}
		e.verificarAlta(t, res, s, 1)
	})

	t.Run("dueño ya registrado en otra empresa (R58)", func(t *testing.T) {
		ruc, email := siguiente()
		est, cab := k.admin(t, http.MethodPost, "/users", map[string]any{"username": email, "email": email, "firstName": "Ya",
			"lastName": "Registrado", "enabled": true, "emailVerified": true,
			"credentials": []map[string]any{{"type": "password", "value": "Sv9!" + azar(8), "temporary": false}}}, nil)
		if est != http.StatusCreated {
			t.Fatalf("usuario previo: %d", est)
		}
		id := cab.Get("Location")[strings.LastIndex(cab.Get("Location"), "/")+1:]
		s := solicitudAlta(ruc, email)
		res, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s)
		if err != nil {
			t.Fatal(err)
		}
		if res.DuenoID != id || !res.DuenoYaRegistrado {
			t.Fatalf("resultado = %+v", res)
		}
		e.verificarAlta(t, res, s, 0)
		var estado string
		if err := a.plat.QueryRow(t.Context(), `SELECT estado FROM usuarios_empresa WHERE tenant_id = $1 AND id = $2`,
			res.TenantID, id).Scan(&estado); err != nil || estado != dominio.EstadoActivo {
			t.Fatalf("estado = %q, %v", estado, err)
		}
		cs := k.correos(t, email, 1)
		if len(cs) != 1 || !strings.Contains(cs[0].Text+cs[0].HTML, s.RazonSocial) {
			t.Fatalf("aviso R58: %+v", cs)
		}
	})

	t.Run("dos ejecuciones a la vez", func(t *testing.T) {
		ruc, email := siguiente()
		s := solicitudAlta(ruc, email)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		ress := make([]aplicacion.ResultadoAlta, 2)
		for i := range 2 {
			wg.Go(func() { ress[i], errs[i] = e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s) })
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil && !errors.Is(err, aplicacion.ErrAltaOcupada) {
				t.Fatalf("ejecución %d: %v", i, err)
			}
		}
		res, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s)
		if err != nil {
			t.Fatal(err)
		}
		e.verificarAlta(t, res, s, 1)
	})

	t.Run("RUC de una empresa migrada (sin altas_empresa)", func(t *testing.T) {
		// La empresa A de nuevaAPI la creó "otro" (no orgctl).
		s := solicitudAlta("20100000001", "x-"+sufijo+"@prueba.test")
		s.RUC = rucValido(100000) // dígito válido distinto; se fuerza el RUC de A abajo
		var rucA string
		if err := a.plat.QueryRow(t.Context(), `SELECT ruc FROM empresas LIMIT 1`).Scan(&rucA); err != nil {
			t.Fatal(err)
		}
		if peru.ValidarRUC(rucA) != nil {
			a.exec(t, `UPDATE empresas SET ruc = $1 WHERE ruc = $2`, s.RUC, rucA)
		} else {
			s.RUC = rucA
		}
		if _, err := e.alta(idp, e.repo).Crear(t.Context(), "plat-1", s); !errors.Is(err, aplicacion.ErrEmpresaExistente) {
			t.Fatalf("err = %v", err)
		}
		if len(k.orgsConRUC(t, s.RUC)) != 0 {
			t.Fatal("no debe crear la organización")
		}
	})
}
