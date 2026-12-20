package aplicacion_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// repoAlta: doble transaccional de RepositorioAlta (lo escrito en una tx que
// falla no queda).
type repoAlta struct {
	mu        sync.Mutex
	avances   map[string]aplicacion.AvanceAlta
	empresas  map[uuid.UUID]dominio.Empresa
	kcOrg     map[uuid.UUID]string
	ests      []dominio.Establecimiento
	tasas     []dominio.TasaImpuesto
	modulos   map[uuid.UUID]dominio.EstadoModulos
	prefs     map[uuid.UUID]dominio.Preferencias
	usuarios  []dominio.UsuarioEmpresa
	auditoria []aplicacion.Auditoria
	eventos   []aplicacion.Evento
	tenantsEv []uuid.UUID
	fallos    map[string]error // "InsertarEmpresa", "FijarOrganizacion", "InsertarUsuario", "Avance:<paso>"
	ocupado   bool
}

func nuevoRepoAlta() *repoAlta {
	return &repoAlta{avances: map[string]aplicacion.AvanceAlta{}, empresas: map[uuid.UUID]dominio.Empresa{},
		kcOrg: map[uuid.UUID]string{}, modulos: map[uuid.UUID]dominio.EstadoModulos{}, prefs: map[uuid.UUID]dominio.Preferencias{},
		fallos: map[string]error{}}
}

func (r *repoAlta) ConBloqueo(ctx context.Context, _ string, fn func(context.Context) error) (bool, error) {
	if r.ocupado {
		return false, nil
	}
	return true, fn(ctx)
}

func (r *repoAlta) Avance(_ context.Context, ruc string) (*aplicacion.AvanceAlta, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.avances[ruc]
	if !ok {
		return nil, nil
	}
	return &a, nil
}

func (r *repoAlta) EmpresaPorRUC(_ context.Context, ruc string) (uuid.UUID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, e := range r.empresas {
		if e.RUC == ruc {
			return id, nil
		}
	}
	return uuid.Nil, dominio.ErrNoEncontrado
}

func (r *repoAlta) Empresa(_ context.Context, id uuid.UUID) (dominio.Empresa, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.empresas[id]
	if !ok {
		return dominio.Empresa{}, dominio.ErrNoEncontrado
	}
	return e, nil
}

func (r *repoAlta) ExisteUbigeo(_ context.Context, u string) (bool, error) { return u == "150101", nil }

func (r *repoAlta) EnTx(ctx context.Context, tid uuid.UUID, fn func(aplicacion.TxAlta) error) error {
	tx := &txAltaMem{r: r, tid: tid}
	if err := fn(tx); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range tx.cambios {
		f()
	}
	return nil
}

type txAltaMem struct {
	r       *repoAlta
	tid     uuid.UUID
	cambios []func()
}

// conTenant: como pg (outbox y auditoría leen el tenant del contexto).
func (t *txAltaMem) conTenant(ctx context.Context) error {
	if id, ok := tenant.From(ctx); !ok || id != t.tid {
		return fmt.Errorf("contexto sin el tenant %s de la tx", t.tid)
	}
	return nil
}

func (t *txAltaMem) falla(op string) error {
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	return t.r.fallos[op]
}

func (t *txAltaMem) InsertarEmpresa(_ context.Context, e dominio.Empresa, _ string) error {
	if err := t.falla("InsertarEmpresa"); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() { t.r.empresas[e.ID] = e })
	return nil
}

func (t *txAltaMem) FijarOrganizacion(_ context.Context, id uuid.UUID, kc string) error {
	if err := t.falla("FijarOrganizacion"); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() { t.r.kcOrg[id] = kc })
	return nil
}

func (t *txAltaMem) InsertarEstablecimiento(_ context.Context, e dominio.Establecimiento, _ string) error {
	t.cambios = append(t.cambios, func() { t.r.ests = append(t.r.ests, e) })
	return nil
}

func (t *txAltaMem) InsertarTasa(_ context.Context, ta dominio.TasaImpuesto, _ string) error {
	t.cambios = append(t.cambios, func() { t.r.tasas = append(t.r.tasas, ta) })
	return nil
}

func (t *txAltaMem) GuardarModulos(_ context.Context, e dominio.EstadoModulos, _ string) error {
	t.cambios = append(t.cambios, func() { t.r.modulos[t.tid] = e })
	return nil
}

func (t *txAltaMem) GuardarPreferencias(_ context.Context, p dominio.Preferencias, _ string) error {
	t.cambios = append(t.cambios, func() { t.r.prefs[t.tid] = p })
	return nil
}

func (t *txAltaMem) InsertarUsuario(_ context.Context, u dominio.UsuarioEmpresa, _ string) error {
	if err := t.falla("InsertarUsuario"); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() { t.r.usuarios = append(t.r.usuarios, u) })
	return nil
}

func (t *txAltaMem) GuardarAvance(_ context.Context, a aplicacion.AvanceAlta) error {
	if err := t.falla("Avance:" + a.Paso); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() { t.r.avances[a.RUC] = a })
	return nil
}

func (t *txAltaMem) Auditar(ctx context.Context, a aplicacion.Auditoria) error {
	if err := t.conTenant(ctx); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() { t.r.auditoria = append(t.r.auditoria, a) })
	return nil
}

func (t *txAltaMem) Publicar(ctx context.Context, e aplicacion.Evento) error {
	if err := t.conTenant(ctx); err != nil {
		return err
	}
	t.cambios = append(t.cambios, func() {
		t.r.eventos = append(t.r.eventos, e)
		t.r.tenantsEv = append(t.r.tenantsEv, t.tid)
	})
	return nil
}

func (r *repoAlta) tipos() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.eventos {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(e.Tipo, "pe.sisventas.organizacion."), ".v1"))
	}
	slices.Sort(out)
	return out
}

type avisosMem struct{ emails []string }

func (a *avisosMem) AvisarAltaEmpresa(_ context.Context, email, _ string) error {
	a.emails = append(a.emails, email)
	return nil
}

const rucPrueba = "20131312955"

func solicitud() dominio.SolicitudAlta {
	return dominio.SolicitudAlta{
		RUC: rucPrueba, RazonSocial: " Comercial Prueba S.A.C. ", DireccionFiscal: "Av. Principal 123", Ubigeo: "150101",
		Dueno: dominio.DuenoAlta{Email: "dueno@prueba.test", Nombres: "Ana", Apellidos: "Pérez"},
	}
}

var relojAlta = aplicacion.ConReloj(func() time.Time { return time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC) })

func nuevaAltaPrueba() (*aplicacion.Alta, *repoAlta, *identidad.Memoria, *avisosMem) {
	repo, idp, av := nuevoRepoAlta(), identidad.NuevaMemoria(), &avisosMem{}
	return aplicacion.NuevaAlta(repo, idp, relojAlta, aplicacion.ConNotificador(av)), repo, idp, av
}

var tiposAlta = []string{"ConfiguracionEmpresaActualizada", "EmpresaRegistrada", "EstablecimientoActualizado",
	"ModulosEmpresaActualizados", "TasasImpuestoActualizadas", "UsuarioEmpresaRegistrado"}

// verificarCompleta: el estado final de un alta con dueño nuevo, sin nada duplicado.
func verificarCompleta(t *testing.T, res aplicacion.ResultadoAlta, repo *repoAlta, idp *identidad.Memoria) {
	t.Helper()
	av := repo.avances[rucPrueba]
	if av.Paso != dominio.PasoCompleta || av.Estado != dominio.AltaCompletada {
		t.Fatalf("avance = %s/%s", av.Paso, av.Estado)
	}
	if got := repo.tipos(); !slices.Equal(got, tiposAlta) {
		t.Fatalf("eventos = %v; quiero %v", got, tiposAlta)
	}
	for _, tid := range repo.tenantsEv {
		if tid != res.TenantID {
			t.Fatalf("evento del tenant %s; quiero %s", tid, res.TenantID)
		}
	}
	if len(repo.empresas) != 1 || len(repo.ests) != 1 || len(repo.tasas) != 1 || len(repo.usuarios) != 1 {
		t.Fatalf("filas: empresas %d, establecimientos %d, tasas %d, usuarios %d",
			len(repo.empresas), len(repo.ests), len(repo.tasas), len(repo.usuarios))
	}
	if repo.kcOrg[res.TenantID] == "" || repo.kcOrg[res.TenantID] != res.KcOrgID {
		t.Fatalf("kc_org_id = %q; resultado %q", repo.kcOrg[res.TenantID], res.KcOrgID)
	}
	orgs := idp.Organizaciones()
	if len(orgs) != 1 || orgs[0].Alias != res.TenantID.String() || orgs[0].RUC != rucPrueba || orgs[0].Nombre != "Comercial Prueba S.A.C." {
		t.Fatalf("organizaciones = %+v", orgs)
	}
	if g := idp.GruposCreados(res.TenantID); len(g) != len(dominio.RolesEmpresa) {
		t.Fatalf("grupos = %v", g)
	}
	if idp.Cuentas() != 1 {
		t.Fatalf("cuentas = %d", idp.Cuentas())
	}
	c, _ := idp.Cuenta(res.DuenoID)
	if c.Invitaciones != 1 || !c.TOTPPedido || !slices.Equal(c.Empresas[res.TenantID], []string{dominio.RolOwner}) {
		t.Fatalf("dueño = %+v", c)
	}
	if v, _ := idp.MfaRequerido(res.DuenoID); !v {
		t.Fatal("mfa_requerido del dueño debe ser true")
	}
	u := repo.usuarios[0]
	if u.ID != res.DuenoID || u.Estado != dominio.EstadoInvitado || !u.Establecimientos.Todos ||
		!slices.Equal(u.Roles, []string{dominio.RolOwner}) || u.Email != "dueno@prueba.test" {
		t.Fatalf("usuario = %+v", u)
	}
}

func TestAlta_Completa(t *testing.T) {
	alta, repo, idp, avisos := nuevaAltaPrueba()
	res, err := alta.Crear(t.Context(), "plat-1", solicitud())
	if err != nil {
		t.Fatal(err)
	}
	if res.YaCompleta || res.Reanudada || res.OrganizacionPrevia || res.DuenoYaRegistrado {
		t.Fatalf("resultado = %+v", res)
	}
	verificarCompleta(t, res, repo, idp)
	if len(avisos.emails) != 0 {
		t.Fatal("dueño nuevo: sin correo de aviso (recibe la invitación)")
	}

	emp := repo.empresas[res.TenantID]
	if emp.RazonSocial != "Comercial Prueba S.A.C." || emp.Estado != dominio.EmpresaActiva || emp.Version != 1 {
		t.Fatalf("empresa = %+v", emp)
	}
	est := repo.ests[0]
	if est.CodigoSunat != "0000" || est.Nombre != "Principal" || !est.EsPuntoVenta || !est.EsAlmacen ||
		!est.HeredaDomicilioFiscal || est.Direccion != emp.DireccionFiscal || est.Ubigeo != emp.Ubigeo || !est.Activo {
		t.Fatalf("establecimiento = %+v", est)
	}
	tasa := repo.tasas[0]
	if tasa.CodigoTributo != "IGV" || tasa.Porcentaje.String() != "18.00" || !tasa.Predeterminada ||
		tasa.VigenteDesde.Format(dominio.FormatoFecha) != "2026-12-19" || tasa.VigenteHasta != nil {
		t.Fatalf("tasa = %+v", tasa)
	}
	if m := repo.modulos[res.TenantID]; !m.Inventario || !m.Caja || !m.Compras || !m.Promociones || !m.FacturacionElectronica {
		t.Fatalf("módulos = %+v", m)
	}
	if p := repo.prefs[res.TenantID]; p != dominio.PreferenciasPredeterminadas() {
		t.Fatalf("preferencias = %+v", p)
	}
	// EmpresaRegistrada con las series de P-ORG-02 en el establecimiento 0000.
	for _, e := range repo.eventos {
		if e.Tipo != aplicacion.TipoEmpresaRegistrada {
			continue
		}
		d := e.Data.(aplicacion.EmpresaRegistradaVista)
		var series []string
		for _, s := range d.SeriesIniciales {
			if s.EstablecimientoID != est.ID {
				t.Fatalf("serie %s de otro establecimiento", s.Serie)
			}
			series = append(series, s.Tipo+":"+s.Serie)
		}
		if want := []string{"01:F001", "03:B001", "07:FC01", "07:BC01", "NV:NV01"}; !slices.Equal(series, want) {
			t.Fatalf("series = %v", series)
		}
		if e.Agregado != res.TenantID || e.Version != 1 || d.RUC != rucPrueba {
			t.Fatalf("EmpresaRegistrada = %+v", e)
		}
	}
	// Auditoría: CREAR de cada agregado con el actor platform-admin.
	if len(repo.auditoria) != 6 {
		t.Fatalf("auditoría = %d", len(repo.auditoria))
	}
	for _, a := range repo.auditoria {
		if a.Actor != "plat-1" || a.Accion != aplicacion.AccionCrear || a.Antes != nil {
			t.Fatalf("auditoría = %+v", a)
		}
	}

	// Repetir: no hace nada.
	llamadas := idp.Llamadas()
	res2, err := alta.Crear(t.Context(), "plat-2", solicitud())
	if err != nil {
		t.Fatal(err)
	}
	if !res2.YaCompleta || res2.TenantID != res.TenantID || res2.DuenoID != res.DuenoID {
		t.Fatalf("repetición = %+v", res2)
	}
	if idp.Llamadas() != llamadas || len(repo.eventos) != len(tiposAlta) {
		t.Fatal("repetir el alta completa no debe llamar al IdP ni publicar")
	}
}

func TestAlta_Validacion(t *testing.T) {
	alta, repo, idp, _ := nuevaAltaPrueba()
	casos := map[string]func(s *dominio.SolicitudAlta){
		"ruc":             func(s *dominio.SolicitudAlta) { s.RUC = "20131312954" },
		"ubigeo":          func(s *dominio.SolicitudAlta) { s.Ubigeo = "999999" },
		"razonSocial":     func(s *dominio.SolicitudAlta) { s.RazonSocial = " " },
		"direccionFiscal": func(s *dominio.SolicitudAlta) { s.DireccionFiscal = "" },
		"duenoEmail":      func(s *dominio.SolicitudAlta) { s.Dueno.Email = "no-es-email" },
		"duenoNombres":    func(s *dominio.SolicitudAlta) { s.Dueno.Nombres = "" },
		"duenoApellidos":  func(s *dominio.SolicitudAlta) { s.Dueno.Apellidos = "" },
		"email":           func(s *dominio.SolicitudAlta) { s.Email = new("x@") },
	}
	for campo, cambiar := range casos {
		s := solicitud()
		cambiar(&s)
		_, err := alta.Crear(t.Context(), "plat-1", s)
		var ev *dominio.ErrValidacion
		if !errors.As(err, &ev) || ev.Campos[campo] == nil {
			t.Fatalf("%s: err = %v", campo, err)
		}
	}
	if len(repo.avances) != 0 || idp.Llamadas() != 0 {
		t.Fatal("una solicitud inválida no toca la BD ni el IdP")
	}
	// Mensajes del RUC por causa.
	for ruc, msg := range map[string]string{"2013131295": "11 dígitos", "2013131295X": "solo dígitos",
		"11131312955": "10, 15, 17 o 20", "20131312954": "verificador"} {
		s := solicitud()
		s.RUC = ruc
		_, err := alta.Crear(t.Context(), "plat-1", s)
		var ev *dominio.ErrValidacion
		if !errors.As(err, &ev) || len(ev.Campos["ruc"]) != 1 || !strings.Contains(ev.Campos["ruc"][0], msg) {
			t.Fatalf("ruc %s: %v", ruc, err)
		}
	}
}

// TestAlta_Reanudacion: un fallo en cada paso (IdP o BD) deja el avance
// registrado; repetir el comando termina el alta sin duplicar nada.
func TestAlta_Reanudacion(t *testing.T) {
	errSim := errors.New("simulado")
	casos := []struct {
		nombre, idp, bd string
		paso            string // paso registrado después del fallo ("" = nada)
	}{
		{"IdP: buscar organización por ruc", "OrganizacionPorRUC", "", ""},
		{"BD: tx de datos", "", "InsertarEmpresa", ""},
		{"IdP: buscar organización por alias", "OrganizacionPorAlias", "", dominio.PasoDatos},
		{"IdP: crear organización", "CrearOrganizacion", "", dominio.PasoDatos},
		{"corte tras crear la organización (kc_org_id sin guardar)", "", "FijarOrganizacion", dominio.PasoDatos},
		{"IdP: grupos", "AsegurarGruposRol", "", dominio.PasoOrgIdP},
		{"BD: avance de grupos", "", "Avance:" + dominio.PasoGrupos, dominio.PasoOrgIdP},
		{"IdP: buscar dueño", "BuscarPorEmail", "", dominio.PasoGrupos},
		{"IdP: crear dueño", "CrearUsuario", "", dominio.PasoGrupos},
		{"IdP: membresía", "AgregarMiembro", "", dominio.PasoGrupos},
		{"IdP: rol owner", "CambiarRoles", "", dominio.PasoGrupos},
		{"corte tras crear el dueño (avance sin guardar)", "", "Avance:" + dominio.PasoDuenoIdP, dominio.PasoGrupos},
		{"IdP: invitación", "EnviarInvitacion", "", dominio.PasoDuenoIdP},
		{"BD: usuarios_empresa", "", "InsertarUsuario", dominio.PasoInvitado},
		{"BD: avance final", "", "Avance:" + dominio.PasoCompleta, dominio.PasoInvitado},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			alta, repo, idp, _ := nuevaAltaPrueba()
			if c.idp != "" {
				idp.FallarEn(c.idp, errSim)
			}
			if c.bd != "" {
				repo.fallos[c.bd] = errSim
			}
			_, err := alta.Crear(t.Context(), "plat-1", solicitud())
			if !errors.Is(err, errSim) {
				t.Fatalf("primer intento: err = %v", err)
			}
			if c.idp != "" && !errors.Is(err, aplicacion.ErrIdentidad) {
				t.Fatalf("un fallo del IdP se informa como ErrIdentidad: %v", err)
			}
			if got := repo.avances[rucPrueba].Paso; got != c.paso {
				t.Fatalf("paso registrado = %q; quiero %q", got, c.paso)
			}
			idp.FallarEn(c.idp, nil)
			delete(repo.fallos, c.bd)
			res, err := alta.Crear(t.Context(), "plat-1", solicitud())
			if err != nil {
				t.Fatal(err)
			}
			if c.paso != "" && (!res.Reanudada || res.PasoInicio != c.paso) {
				t.Fatalf("resultado = %+v", res)
			}
			verificarCompleta(t, res, repo, idp)
		})
	}
}

func TestAlta_OrganizacionPrevia(t *testing.T) {
	alta, repo, idp, _ := nuevaAltaPrueba()
	previo := uuid.Must(uuid.NewV7())
	idp.SembrarOrganizacion(aplicacion.OrganizacionIdP{ID: "kc-1", Alias: previo.String(), Nombre: "Comercial Prueba S.A.C.", RUC: rucPrueba})
	res, err := alta.Crear(t.Context(), "plat-1", solicitud())
	if err != nil {
		t.Fatal(err)
	}
	if res.TenantID != previo || res.KcOrgID != "kc-1" || !res.OrganizacionPrevia {
		t.Fatalf("R159: resultado = %+v", res)
	}
	verificarCompleta(t, res, repo, idp)
}

func TestAlta_DuenoExistente(t *testing.T) {
	alta, repo, idp, avisos := nuevaAltaPrueba()
	otra := uuid.Must(uuid.NewV7())
	id := idp.Sembrar("dueno@prueba.test", map[uuid.UUID][]string{otra: {dominio.RolVendedor}})
	res, err := alta.Crear(t.Context(), "plat-1", solicitud())
	if err != nil {
		t.Fatal(err)
	}
	if res.DuenoID != id || !res.DuenoYaRegistrado {
		t.Fatalf("resultado = %+v", res)
	}
	c, _ := idp.Cuenta(id)
	if c.Invitaciones != 0 || !slices.Equal(c.Empresas[res.TenantID], []string{dominio.RolOwner}) ||
		!slices.Equal(c.Empresas[otra], []string{dominio.RolVendedor}) {
		t.Fatalf("cuenta = %+v", c)
	}
	if v, _ := idp.MfaRequerido(id); !v {
		t.Fatal("mfa_requerido del dueño debe ser true")
	}
	if repo.usuarios[0].Estado != dominio.EstadoActivo {
		t.Fatalf("estado = %s; quiero ACTIVO (invitación completada antes)", repo.usuarios[0].Estado)
	}
	if !slices.Equal(avisos.emails, []string{"dueno@prueba.test"}) {
		t.Fatalf("avisos = %v", avisos.emails)
	}
}

func TestAlta_Conflictos(t *testing.T) {
	t.Run("empresa existente fuera de orgctl", func(t *testing.T) {
		alta, repo, _, _ := nuevaAltaPrueba()
		repo.empresas[uuid.New()] = dominio.Empresa{RUC: rucPrueba}
		if _, err := alta.Crear(t.Context(), "plat-1", solicitud()); !errors.Is(err, aplicacion.ErrEmpresaExistente) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("alta en curso con otro dueño", func(t *testing.T) {
		alta, repo, idp, _ := nuevaAltaPrueba()
		idp.FallarEn("CrearOrganizacion", errors.New("x"))
		_, _ = alta.Crear(t.Context(), "plat-1", solicitud())
		idp.FallarEn("CrearOrganizacion", nil)
		s := solicitud()
		s.Dueno.Email = "otro@prueba.test"
		if _, err := alta.Crear(t.Context(), "plat-1", s); !errors.Is(err, aplicacion.ErrAltaDistinta) {
			t.Fatalf("err = %v", err)
		}
		s.Dueno.Email = " DUENO@prueba.test "
		if _, err := alta.Crear(t.Context(), "plat-1", s); err != nil {
			t.Fatalf("mismo email con otras mayúsculas: %v", err)
		}
		if len(repo.usuarios) != 1 {
			t.Fatal("sin completar")
		}
	})
	t.Run("dos organizaciones con el ruc", func(t *testing.T) {
		alta, _, idp, _ := nuevaAltaPrueba()
		for range 2 {
			idp.SembrarOrganizacion(aplicacion.OrganizacionIdP{Alias: uuid.NewString(), RUC: rucPrueba})
		}
		if _, err := alta.Crear(t.Context(), "plat-1", solicitud()); !errors.Is(err, aplicacion.ErrOrganizacionAjena) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("alias del tenant con otro ruc", func(t *testing.T) {
		alta, repo, idp, _ := nuevaAltaPrueba()
		idp.FallarEn("CrearOrganizacion", errors.New("x"))
		_, _ = alta.Crear(t.Context(), "plat-1", solicitud())
		idp.FallarEn("CrearOrganizacion", nil)
		tid := repo.avances[rucPrueba].Detalle.TenantID
		idp.SembrarOrganizacion(aplicacion.OrganizacionIdP{Alias: tid.String(), RUC: "20100047218"})
		if _, err := alta.Crear(t.Context(), "plat-1", solicitud()); !errors.Is(err, aplicacion.ErrOrganizacionAjena) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("ruc de otra organización al crear", func(t *testing.T) {
		alta, _, idp, _ := nuevaAltaPrueba()
		idp.FallarEn("CrearOrganizacion", errors.New("x"))
		_, _ = alta.Crear(t.Context(), "plat-1", solicitud())
		idp.FallarEn("CrearOrganizacion", nil)
		idp.SembrarOrganizacion(aplicacion.OrganizacionIdP{Alias: uuid.NewString(), RUC: rucPrueba})
		if _, err := alta.Crear(t.Context(), "plat-1", solicitud()); !errors.Is(err, aplicacion.ErrOrganizacionAjena) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("otra ejecución con el bloqueo", func(t *testing.T) {
		alta, repo, _, _ := nuevaAltaPrueba()
		repo.ocupado = true
		if _, err := alta.Crear(t.Context(), "plat-1", solicitud()); !errors.Is(err, aplicacion.ErrAltaOcupada) {
			t.Fatalf("err = %v", err)
		}
	})
}

// El tenant de los eventos lo fija el repositorio (EnTx); el caso de uso no
// necesita tenant en el contexto.
func TestAlta_SinTenantEnContexto(t *testing.T) {
	alta, _, _, _ := nuevaAltaPrueba()
	ctx := context.Background()
	if _, ok := tenant.From(ctx); ok {
		t.Fatal("contexto con tenant")
	}
	if _, err := alta.Crear(ctx, "plat-1", solicitud()); err != nil {
		t.Fatal(fmt.Errorf("alta sin tenant en el contexto: %w", err))
	}
}
