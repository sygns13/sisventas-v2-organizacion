package aplicacion_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// --- Tx de usuarios en el doble del repositorio ---

func (m *memoria) TipoDocumento(_ context.Context, codigo string) (*dominio.TipoDocumento, error) {
	switch codigo {
	case "1":
		return &dominio.TipoDocumento{Codigo: "1", LongitudMin: new(8), LongitudMax: new(8), SoloDigitos: true}, nil
	case "4":
		return &dominio.TipoDocumento{Codigo: "4", LongitudMax: new(12)}, nil
	}
	return nil, nil
}

func (m *memoria) EstablecimientosExistentes(_ context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, id := range ids {
		if _, ok := m.ests[id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (m *memoria) UsuarioDuplicado(_ context.Context, email string, tipo, numero *string, excluir string) (aplicacion.DuplicadosUsuario, error) {
	var d aplicacion.DuplicadosUsuario
	for id, u := range m.usuarios {
		if id == excluir || u.Estado == dominio.EstadoFallido {
			continue
		}
		d.Email = d.Email || strings.EqualFold(u.Email, email)
		d.Documento = d.Documento || (tipo != nil && numero != nil && u.TipoDocumento != nil &&
			*u.TipoDocumento == *tipo && *u.NumeroDocumento == *numero)
	}
	return d, nil
}

func (m *memoria) InsertarUsuario(_ context.Context, u dominio.UsuarioEmpresa, _ string) error {
	m.usuarios[u.ID] = u
	return nil
}

func (m *memoria) ConfirmarUsuario(_ context.Context, op string, u dominio.UsuarioEmpresa, _ string) error {
	if p, ok := m.usuarios[op]; !ok || p.Estado != dominio.EstadoPendienteIdP {
		return dominio.ErrNoEncontrado
	}
	if _, ok := m.usuarios[u.ID]; ok {
		return dominio.ErrDuplicado
	}
	delete(m.usuarios, op)
	m.usuarios[u.ID] = u
	return nil
}

func (m *memoria) MarcarUsuarioFallido(_ context.Context, op string) error {
	if u, ok := m.usuarios[op]; ok && u.Estado == dominio.EstadoPendienteIdP {
		u.Estado = dominio.EstadoFallido
		m.usuarios[op] = u
	}
	return nil
}

func (m *memoria) UsuarioParaActualizar(_ context.Context, id string) (dominio.UsuarioEmpresa, error) {
	u, ok := m.usuarios[id]
	if !ok {
		return dominio.UsuarioEmpresa{}, dominio.ErrNoEncontrado
	}
	return u, nil
}

func (m *memoria) GuardarUsuario(_ context.Context, u dominio.UsuarioEmpresa, _ string) error {
	// Índice único parcial del email (00004): segunda barrera.
	for id, o := range m.usuarios {
		if id != u.ID && o.Estado != dominio.EstadoFallido && strings.EqualFold(o.Email, u.Email) {
			return dominio.ErrDuplicado
		}
	}
	m.usuarios[u.ID] = u
	return nil
}

func (m *memoria) OwnersActivos(context.Context) (int, error) {
	n := 0
	for _, u := range m.usuarios {
		if u.OwnerActivo() {
			n++
		}
	}
	return n, nil
}

// --- Fixtures ---

type avisos struct {
	mu     sync.Mutex
	envios []string // email|empresa
	err    error
}

func (a *avisos) AvisarAltaEmpresa(_ context.Context, email, empresa string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.envios = append(a.envios, email+"|"+empresa)
	return a.err
}

type escenario struct {
	m    *memoria
	idp  *identidad.Memoria
	av   *avisos
	s    *aplicacion.Servicio
	ctx  context.Context
	tid  uuid.UUID
	est  uuid.UUID // establecimiento del tenant
	otro uuid.UUID // otro tenant
}

var (
	admin = aplicacion.Actor{Sub: "11111111-1111-4111-8111-111111111111", Roles: []string{dominio.RolAdmin}}
	owner = aplicacion.Actor{Sub: "22222222-2222-4222-8222-222222222222", Roles: []string{dominio.RolOwner}}
)

func nuevoEscenario(t *testing.T) *escenario {
	t.Helper()
	tid := uuid.MustParse("01938f00-0000-7000-8000-00000000000a")
	e := &escenario{m: nuevaMemoria(tid), idp: identidad.NuevaMemoria(), av: &avisos{}, tid: tid,
		est: uuid.MustParse("01938f00-0000-7000-8000-0000000a0001"), otro: uuid.MustParse("01938f00-0000-7000-8000-00000000000b")}
	e.m.ests[e.est] = dominio.Establecimiento{ID: e.est, Nombre: "Principal", CodigoSunat: "0000", EsPuntoVenta: true, Activo: true, Version: 1}
	e.s = aplicacion.NuevoServicio(e.m, e.idp, aplicacion.ConNotificador(e.av))
	e.ctx = tenant.With(t.Context(), tid)
	return e
}

func vendedor(email string) dominio.UsuarioNuevo {
	return dominio.UsuarioNuevo{Email: email, DatosUsuario: dominio.DatosUsuario{
		Nombres: " Ana ", Apellidos: "Pérez", TipoDocumento: new("1"), NumeroDocumento: new("40000000"),
		Roles: []string{dominio.RolVendedor},
	}}
}

// sembrarUsuario deja un usuario en la BD y en el IdP (miembro del tenant con
// sus roles). Devuelve el id.
func (e *escenario) sembrarUsuario(email string, estado string, roles ...string) string {
	id := e.idp.Sembrar(email, map[uuid.UUID][]string{e.tid: roles})
	e.m.usuarios[id] = dominio.UsuarioEmpresa{ID: id, Email: email, Nombres: "N", Apellidos: "A", Roles: roles,
		Establecimientos: dominio.Asignacion{Todos: true, IDs: []uuid.UUID{}}, Estado: estado, Version: 1}
	return id
}

func (e *escenario) tipos() []string {
	var out []string
	for _, ev := range e.m.eventos {
		out = append(out, ev.Tipo)
	}
	return out
}

func esValidacion(t *testing.T, err error, campo string) {
	t.Helper()
	var v *dominio.ErrValidacion
	if !errors.As(err, &v) || v.Campos[campo] == nil {
		t.Fatalf("se esperaba 422 en %s, fue %v", campo, err)
	}
}

// --- Crear (H-ORG-07, design §6.2) ---

func TestCrearUsuario_Invitado(t *testing.T) {
	e := nuevoEscenario(t)
	n := vendedor(" Ana@Empresa.PE ")
	n.Establecimientos = dominio.Asignacion{IDs: []uuid.UUID{e.est}}
	r, err := e.s.CrearUsuario(e.ctx, admin, n)
	if err != nil {
		t.Fatal(err)
	}
	u := r.Usuario
	if r.YaRegistrado || u.Estado != dominio.EstadoInvitado || u.Version != 1 || u.Email != "ana@empresa.pe" || u.Nombres != "Ana" ||
		!slices.Equal(u.Establecimientos.IDs, []uuid.UUID{e.est}) {
		t.Fatalf("resultado %+v", r)
	}
	c, ok := e.idp.Cuenta(u.ID)
	if !ok || c.Email != "ana@empresa.pe" || c.Op == "" || c.Invitaciones != 1 || c.TOTPPedido ||
		!slices.Equal(c.Empresas[e.tid], []string{dominio.RolVendedor}) {
		t.Fatalf("IdP %+v", c)
	}
	if g, ok := e.m.usuarios[u.ID]; !ok || g.Estado != dominio.EstadoInvitado || len(e.m.usuarios) != 1 {
		t.Fatalf("BD %+v", e.m.usuarios)
	}
	if v, fijado := e.idp.MfaRequerido(u.ID); !fijado || v {
		t.Fatalf("mfa_requerido %v %v", v, fijado)
	}
	if !slices.Equal(e.tipos(), []string{aplicacion.TipoUsuarioEmpresaRegistrado}) || e.m.eventos[0].Version != 1 ||
		e.m.eventos[0].Agregado.String() != u.ID || e.m.auditoria[0].Accion != aplicacion.AccionCrear {
		t.Fatalf("eventos %v auditoría %+v", e.m.eventos, e.m.auditoria)
	}
	ev := e.m.eventos[0].Data.(aplicacion.UsuarioEventoVista)
	if ev.UsuarioID != u.ID || ev.Estado != dominio.EstadoInvitado || len(ev.EstablecimientoIDs) != 1 {
		t.Fatalf("data %+v", ev)
	}
	if len(e.av.envios) != 0 {
		t.Fatal("un usuario nuevo recibe la invitación, no el aviso")
	}
}

// Un empresa-admin en una empresa con MFA obligatorio: invitación con
// CONFIGURE_TOTP y mfa_requerido = true (R48).
func TestCrearUsuario_AdminConMFA(t *testing.T) {
	e := nuevoEscenario(t)
	e.m.prefs = new(dominio.PreferenciasPredeterminadas())
	e.m.prefs.MfaObligatorioAdmins = true
	n := vendedor("jefe@empresa.pe")
	n.Roles = []string{dominio.RolAdmin}
	r, err := e.s.CrearUsuario(e.ctx, owner, n)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(r.Usuario.ID)
	if v, _ := e.idp.MfaRequerido(r.Usuario.ID); !c.TOTPPedido || !v {
		t.Fatalf("TOTP %v mfa %v", c.TOTPPedido, v)
	}
}

// IDN-R4: un empresa-admin no asigna empresa-owner; nadie asigna
// platform-admin; un vendedor no asigna nada. Nada llega al IdP.
func TestCrearUsuario_IDNR4(t *testing.T) {
	for nombre, c := range map[string]struct {
		actor aplicacion.Actor
		rol   string
	}{
		"admin asigna owner":     {admin, dominio.RolOwner},
		"owner asigna platform":  {owner, dominio.RolPlataforma},
		"vendedor asigna cajero": {aplicacion.Actor{Sub: "x", Roles: []string{dominio.RolVendedor}}, dominio.RolCajero},
	} {
		t.Run(nombre, func(t *testing.T) {
			e := nuevoEscenario(t)
			n := vendedor("a@empresa.pe")
			n.Roles = []string{c.rol}
			if _, err := e.s.CrearUsuario(e.ctx, c.actor, n); !errors.Is(err, dominio.ErrRolNoPermitido) {
				t.Fatalf("se esperaba ErrRolNoPermitido, fue %v", err)
			}
			if e.idp.Llamadas() != 0 || len(e.m.usuarios) != 0 {
				t.Fatal("no debió tocar el IdP ni la BD")
			}
		})
	}
	// Un owner sí asigna empresa-owner.
	e := nuevoEscenario(t)
	n := vendedor("socio@empresa.pe")
	n.Roles = []string{dominio.RolOwner, dominio.RolAdmin}
	if r, err := e.s.CrearUsuario(e.ctx, owner, n); err != nil || !slices.Equal(r.Usuario.Roles, n.Roles) {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestCrearUsuario_Validaciones(t *testing.T) {
	cambiar := func(f func(*dominio.UsuarioNuevo)) dominio.UsuarioNuevo {
		n := vendedor("a@empresa.pe")
		f(&n)
		return n
	}
	for nombre, c := range map[string]struct {
		n     dominio.UsuarioNuevo
		campo string
	}{
		"email inválido":        {cambiar(func(n *dominio.UsuarioNuevo) { n.Email = "no-es-email" }), "email"},
		"DNI corto":             {cambiar(func(n *dominio.UsuarioNuevo) { n.NumeroDocumento = new("123") }), "numeroDocumento"},
		"tipo inexistente":      {cambiar(func(n *dominio.UsuarioNuevo) { n.TipoDocumento = new("Z") }), "tipoDocumento"},
		"sin roles":             {cambiar(func(n *dominio.UsuarioNuevo) { n.Roles = nil }), "roles"},
		"rol desconocido":       {cambiar(func(n *dominio.UsuarioNuevo) { n.Roles = []string{"superusuario"} }), "roles"},
		"establecimiento ajeno": {cambiar(func(n *dominio.UsuarioNuevo) { n.Establecimientos.IDs = []uuid.UUID{uuid.New()} }), "establecimientos"},
		"todos con lista": {cambiar(func(n *dominio.UsuarioNuevo) {
			n.Establecimientos = dominio.Asignacion{Todos: true, IDs: []uuid.UUID{uuid.New()}}
		}), "establecimientos"},
		"nombres vacíos":  {cambiar(func(n *dominio.UsuarioNuevo) { n.Nombres = "  " }), "nombres"},
		"número sin tipo": {cambiar(func(n *dominio.UsuarioNuevo) { n.TipoDocumento = nil }), "tipoDocumento"},
	} {
		t.Run(nombre, func(t *testing.T) {
			e := nuevoEscenario(t)
			_, err := e.s.CrearUsuario(e.ctx, admin, c.n)
			esValidacion(t, err, c.campo)
			if e.idp.Llamadas() != 0 || len(e.m.usuarios) != 0 {
				t.Fatal("no debió tocar el IdP ni la BD")
			}
		})
	}
}

func TestCrearUsuario_Duplicados(t *testing.T) {
	e := nuevoEscenario(t)
	if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ANA@empresa.pe")); !errors.Is(err, dominio.ErrDuplicado) {
		t.Fatalf("email repetido: %v", err)
	}
	_, err := e.s.CrearUsuario(e.ctx, admin, vendedor("otra@empresa.pe"))
	esValidacion(t, err, "numeroDocumento")
}

// R58: el email ya existe en el realm (usuario de otra empresa): se agrega
// como miembro con sus roles en esta empresa, sin invitación y con aviso.
func TestCrearUsuario_ExistenteEnRealm(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.idp.Sembrar("multi@x.pe", map[uuid.UUID][]string{e.otro: {dominio.RolAdmin}})
	r, err := e.s.CrearUsuario(e.ctx, admin, vendedor("multi@x.pe"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(id)
	if !r.YaRegistrado || r.Usuario.ID != id || r.Usuario.Estado != dominio.EstadoActivo || e.idp.Cuentas() != 1 ||
		c.Invitaciones != 0 || !slices.Equal(c.Empresas[e.tid], []string{dominio.RolVendedor}) ||
		!slices.Equal(c.Empresas[e.otro], []string{dominio.RolAdmin}) {
		t.Fatalf("resultado %+v cuenta %+v", r, c)
	}
	if !slices.Equal(e.av.envios, []string{"multi@x.pe|Andina"}) {
		t.Fatalf("avisos %v", e.av.envios)
	}
}

// El aviso es el mejor esfuerzo: si falla, el alta queda hecha.
func TestCrearUsuario_AvisoFallaSinDeshacer(t *testing.T) {
	e := nuevoEscenario(t)
	e.av.err = errors.New("smtp caído")
	e.idp.Sembrar("multi@x.pe", map[uuid.UUID][]string{e.otro: {dominio.RolCajero}})
	if r, err := e.s.CrearUsuario(e.ctx, admin, vendedor("multi@x.pe")); err != nil || !r.YaRegistrado {
		t.Fatalf("%v %+v", err, r)
	}
}

// Un usuario existente deshabilitado (inactivo en todas sus empresas) se
// habilita al agregarlo; queda INVITADO si no completó su invitación.
func TestCrearUsuario_ExistenteDeshabilitado(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.idp.Sembrar("viejo@x.pe", map[uuid.UUID][]string{e.otro: {}})
	_ = e.idp.Habilitar(e.ctx, id, false)
	r, err := e.s.CrearUsuario(e.ctx, admin, vendedor("viejo@x.pe"))
	if c, _ := e.idp.Cuenta(id); err != nil || !c.Habilitado || r.Usuario.Estado != dominio.EstadoActivo {
		t.Fatalf("%v %+v %+v", err, r, c)
	}
}

// Fallo del IdP después de crear el usuario: se borra el usuario creado por
// esta operación y el alta queda FALLIDO (sin huérfanos); reintentar con el
// mismo email funciona.
func TestCrearUsuario_CompensaUsuarioNuevo(t *testing.T) {
	for _, paso := range []string{"EmpresasDelUsuario", "AgregarMiembro", "CambiarRoles", "EnviarInvitacion", "FijarMfaRequerido"} {
		t.Run(paso, func(t *testing.T) {
			e := nuevoEscenario(t)
			e.idp.FallarEn(paso, errors.New("IdP caído"))
			_, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe"))
			if !errors.Is(err, aplicacion.ErrIdentidad) {
				t.Fatalf("se esperaba ErrIdentidad, fue %v", err)
			}
			if e.idp.Cuentas() != 0 {
				t.Fatal("quedó un usuario huérfano en el IdP")
			}
			if len(e.m.usuarios) != 1 || slices.Collect(mapsValues(e.m.usuarios))[0].Estado != dominio.EstadoFallido ||
				len(e.m.eventos) != 0 {
				t.Fatalf("BD %+v eventos %v", e.m.usuarios, e.m.eventos)
			}
			e.idp.FallarEn(paso, nil)
			if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe")); err != nil {
				t.Fatalf("reintento: %v", err)
			}
		})
	}
}

// Si la segunda transacción falla (outbox), también se compensa.
func TestCrearUsuario_CompensaSiFallaLaBD(t *testing.T) {
	e := nuevoEscenario(t)
	e.m.fallo = errors.New("outbox caído")
	if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe")); err == nil {
		t.Fatal("se esperaba error")
	}
	if e.idp.Cuentas() != 0 {
		t.Fatal("quedó un usuario huérfano en el IdP")
	}
}

// Usuario existente (R58): la compensación no lo borra; solo quita la
// membresía y los grupos que agregó esta operación.
func TestCrearUsuario_CompensaUsuarioExistente(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.idp.Sembrar("multi@x.pe", map[uuid.UUID][]string{e.otro: {dominio.RolCajero}})
	e.idp.FallarEn("FijarMfaRequerido", errors.New("IdP caído"))
	if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("multi@x.pe")); !errors.Is(err, aplicacion.ErrIdentidad) {
		t.Fatalf("se esperaba ErrIdentidad, fue %v", err)
	}
	c, ok := e.idp.Cuenta(id)
	if _, miembro := c.Empresas[e.tid]; !ok || miembro || !slices.Equal(c.Empresas[e.otro], []string{dominio.RolCajero}) {
		t.Fatalf("cuenta %+v", c)
	}
	if len(e.av.envios) != 0 {
		t.Fatal("sin alta no hay aviso")
	}
}

// Un rol sin grupo rol-* en la organización → 422 en roles, nada en el IdP.
func TestCrearUsuario_RolSinGrupo(t *testing.T) {
	e := nuevoEscenario(t)
	e.idp.QuitarGrupo(e.tid, dominio.RolVendedor)
	_, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe"))
	esValidacion(t, err, "roles")
	if e.idp.Cuentas() != 0 {
		t.Fatal("no debió crear el usuario")
	}
}

func TestCrearUsuario_CreacionFallida(t *testing.T) {
	e := nuevoEscenario(t)
	e.idp.FallarEn("CrearUsuario", errors.New("timeout"))
	if _, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe")); !errors.Is(err, aplicacion.ErrIdentidad) {
		t.Fatalf("%v", err)
	}
	// RolesSinGrupo y CrearUsuario; nada que compensar en el IdP, el alta queda FALLIDO.
	if e.idp.Llamadas() != 2 || e.idp.Cuentas() != 0 || slices.Collect(mapsValues(e.m.usuarios))[0].Estado != dominio.EstadoFallido {
		t.Fatalf("llamadas %d cuentas %d", e.idp.Llamadas(), e.idp.Cuentas())
	}
}

// --- Modificar ---

func TestModificarUsuario_RolesYEstablecimientos(t *testing.T) {
	e := nuevoEscenario(t)
	e.m.prefs = new(dominio.PreferenciasPredeterminadas())
	e.m.prefs.MfaObligatorioAdmins = true
	id := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	d := dominio.DatosUsuario{Nombres: "Ana", Apellidos: "Pérez", Roles: []string{dominio.RolCajero, dominio.RolAdmin},
		Establecimientos: dominio.Asignacion{IDs: []uuid.UUID{e.est}}}
	u, err := e.s.ModificarUsuario(e.ctx, owner, id, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(id)
	if u.Version != 2 || !slices.Equal(u.Roles, []string{dominio.RolAdmin, dominio.RolCajero}) ||
		len(c.Empresas[e.tid]) != 2 || slices.Contains(c.Empresas[e.tid], dominio.RolVendedor) {
		t.Fatalf("usuario %+v IdP %+v", u, c)
	}
	if v, _ := e.idp.MfaRequerido(id); !v {
		t.Fatal("al pasar a admin con MFA obligatorio, mfa_requerido = true")
	}
	if !slices.Equal(e.tipos(), []string{aplicacion.TipoUsuarioEmpresaActualizado}) || e.m.eventos[0].Version != 2 {
		t.Fatalf("eventos %v", e.m.eventos)
	}
	// Sin cambio de roles no llama al IdP para roles ni MFA.
	antes := e.idp.Llamadas()
	d.Telefono = new("999")
	if _, err := e.s.ModificarUsuario(e.ctx, owner, id, 2, d); err != nil || e.idp.Llamadas() != antes {
		t.Fatalf("%v llamadas %d → %d", err, antes, e.idp.Llamadas())
	}
}

func TestModificarUsuario_Reglas(t *testing.T) {
	e := nuevoEscenario(t)
	idOwner := e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	idVend := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	datos := func(roles ...string) dominio.DatosUsuario {
		return dominio.DatosUsuario{Nombres: "N", Apellidos: "A", Roles: roles, Establecimientos: dominio.Asignacion{Todos: true}}
	}
	// ORG-R5: quitar el rol al último owner activo.
	_, err := e.s.ModificarUsuario(e.ctx, owner, idOwner, 1, datos(dominio.RolAdmin))
	esValidacion(t, err, "roles")
	// IDN-R4: un admin no gestiona a un owner ni sube a nadie a owner.
	if _, err := e.s.ModificarUsuario(e.ctx, admin, idOwner, 1, datos(dominio.RolOwner)); !errors.Is(err, dominio.ErrRolNoPermitido) {
		t.Fatalf("admin sobre owner: %v", err)
	}
	if _, err := e.s.ModificarUsuario(e.ctx, admin, idVend, 1, datos(dominio.RolOwner)); !errors.Is(err, dominio.ErrRolNoPermitido) {
		t.Fatalf("admin asigna owner: %v", err)
	}
	if _, err := e.s.ModificarUsuario(e.ctx, admin, idVend, 7, datos(dominio.RolCajero)); !errors.Is(err, dominio.ErrVersion) {
		t.Fatalf("versión: %v", err)
	}
	if _, err := e.s.ModificarUsuario(e.ctx, admin, uuid.NewString(), 1, datos(dominio.RolCajero)); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("inexistente: %v", err)
	}
	// Con dos owners activos sí se puede quitar el rol a uno.
	e.sembrarUsuario("socio@empresa.pe", dominio.EstadoInvitado, dominio.RolOwner)
	if _, err := e.s.ModificarUsuario(e.ctx, owner, idOwner, 1, datos(dominio.RolAdmin)); err != nil {
		t.Fatal(err)
	}
}

// Un alta en curso o compensada no existe para la API.
func TestModificarUsuario_FallidoNoVisible(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("f@empresa.pe", dominio.EstadoFallido, dominio.RolVendedor)
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
}

// Un inactivo no tiene grupos en la empresa: cambiar sus roles no los pone.
func TestModificarUsuario_InactivoSinGrupos(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ModificarUsuario(e.ctx, admin, id, 2, dominio.DatosUsuario{Nombres: "N", Apellidos: "A",
		Roles: []string{dominio.RolCajero}, Establecimientos: dominio.Asignacion{Todos: true}}); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.idp.Cuenta(id); len(c.Empresas[e.tid]) != 0 {
		t.Fatalf("grupos %v", c.Empresas[e.tid])
	}
	if err := e.s.ActivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.idp.Cuenta(id); !slices.Equal(c.Empresas[e.tid], []string{dominio.RolCajero}) {
		t.Fatalf("al activar: %v", c.Empresas[e.tid])
	}
}

// --- Desactivar / activar ---

func TestDesactivarUsuario_UnicaEmpresa(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(id)
	if c.Habilitado || c.Sesiones != 1 || len(c.Empresas[e.tid]) != 0 || e.m.usuarios[id].Estado != dominio.EstadoInactivo {
		t.Fatalf("cuenta %+v", c)
	}
	if !slices.Equal(e.tipos(), []string{aplicacion.TipoUsuarioEmpresaDesactivado}) {
		t.Fatalf("eventos %v", e.tipos())
	}
	// Idempotente: sin evento ni llamadas nuevas al IdP.
	antes := e.idp.Llamadas()
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); err != nil || len(e.m.eventos) != 1 || e.idp.Llamadas() != antes {
		t.Fatalf("%v eventos %d", err, len(e.m.eventos))
	}
	// Activar: habilitado, grupos de vuelta, ACTIVO.
	if err := e.s.ActivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	c, _ = e.idp.Cuenta(id)
	if !c.Habilitado || !slices.Equal(c.Empresas[e.tid], []string{dominio.RolVendedor}) || e.m.usuarios[id].Estado != dominio.EstadoActivo ||
		e.m.usuarios[id].Version != 3 || e.tipos()[1] != aplicacion.TipoUsuarioEmpresaActualizado {
		t.Fatalf("cuenta %+v usuario %+v", c, e.m.usuarios[id])
	}
	if err := e.s.ActivarUsuario(e.ctx, admin, id); err != nil || len(e.m.eventos) != 2 {
		t.Fatalf("activar dos veces: %v %d", err, len(e.m.eventos))
	}
}

// Un usuario de varias empresas (decisión de T6): se le quitan los grupos de
// esta empresa, pero sigue habilitado y con sus sesiones.
func TestDesactivarUsuario_VariasEmpresas(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("multi@x.pe", dominio.EstadoActivo, dominio.RolVendedor)
	_ = e.idp.AgregarMiembro(e.ctx, e.otro, id)
	_ = e.idp.CambiarRoles(e.ctx, e.otro, id, []string{dominio.RolAdmin}, nil)
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(id)
	if !c.Habilitado || c.Sesiones != 0 || len(c.Empresas[e.tid]) != 0 || !slices.Equal(c.Empresas[e.otro], []string{dominio.RolAdmin}) {
		t.Fatalf("cuenta %+v", c)
	}
}

func TestDesactivarUsuario_Protecciones(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("admin@empresa.pe", dominio.EstadoActivo, dominio.RolAdmin)
	// El id del actor: sembrado con el sub de admin.
	e.m.usuarios[admin.Sub] = dominio.UsuarioEmpresa{ID: admin.Sub, Email: "yo@empresa.pe", Roles: []string{dominio.RolAdmin},
		Estado: dominio.EstadoActivo, Version: 1}
	esValidacion(t, e.s.DesactivarUsuario(e.ctx, admin, admin.Sub), "activo")
	idOwner := e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	esValidacion(t, e.s.DesactivarUsuario(e.ctx, owner, idOwner), "activo")
	if err := e.s.DesactivarUsuario(e.ctx, admin, idOwner); !errors.Is(err, dominio.ErrRolNoPermitido) {
		t.Fatalf("admin desactiva owner: %v", err)
	}
	if c, _ := e.idp.Cuenta(idOwner); !c.Habilitado {
		t.Fatal("no debió tocar el IdP")
	}
}

// IdP caído: la tx se deshace (el usuario sigue ACTIVO) → 503.
func TestDesactivarUsuario_IdPCaido(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.FallarEn("CerrarSesiones", errors.New("caído"))
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); !errors.Is(err, aplicacion.ErrIdentidad) {
		t.Fatalf("%v", err)
	}
	if e.m.usuarios[id].Estado != dominio.EstadoActivo || len(e.m.eventos) != 0 {
		t.Fatalf("usuario %+v", e.m.usuarios[id])
	}
}

func TestActivarUsuario_InvitacionPendiente(t *testing.T) {
	e := nuevoEscenario(t)
	r, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe"))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Usuario.ID
	if err := e.s.DesactivarUsuario(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ActivarUsuario(e.ctx, admin, id); err != nil || e.m.usuarios[id].Estado != dominio.EstadoInvitado {
		t.Fatalf("%v %+v", err, e.m.usuarios[id])
	}
}

// --- Reenviar invitación / restablecer MFA ---

func TestReenviarInvitacion(t *testing.T) {
	e := nuevoEscenario(t)
	r, err := e.s.CrearUsuario(e.ctx, admin, vendedor("ana@empresa.pe"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.ReenviarInvitacion(e.ctx, admin, r.Usuario.ID); err != nil {
		t.Fatal(err)
	}
	c, _ := e.idp.Cuenta(r.Usuario.ID)
	ultima := e.m.auditoria[len(e.m.auditoria)-1]
	if c.Invitaciones != 2 || ultima.Accion != aplicacion.AccionReenviarInvitacion || len(e.m.eventos) != 1 {
		t.Fatalf("invitaciones %d auditoría %+v", c.Invitaciones, ultima)
	}
	activo := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	esValidacion(t, e.s.ReenviarInvitacion(e.ctx, admin, activo), "estado")
}

func TestRestablecerMfa(t *testing.T) {
	e := nuevoEscenario(t)
	id := e.sembrarUsuario("v@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	if err := e.s.RestablecerMfa(e.ctx, admin, id); err != nil {
		t.Fatal(err)
	}
	if a := e.m.auditoria[len(e.m.auditoria)-1]; a.Accion != aplicacion.AccionRestablecerMfa || a.EntidadID != id {
		t.Fatalf("auditoría %+v", a)
	}
	e.idp.FallarEn("RestablecerOTP", errors.New("caído"))
	n := len(e.m.auditoria)
	if err := e.s.RestablecerMfa(e.ctx, admin, id); !errors.Is(err, aplicacion.ErrIdentidad) || len(e.m.auditoria) != n {
		t.Fatalf("%v auditoría %d → %d", err, n, len(e.m.auditoria))
	}
	idOwner := e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	if err := e.s.RestablecerMfa(e.ctx, admin, idOwner); !errors.Is(err, dominio.ErrRolNoPermitido) {
		t.Fatalf("admin sobre owner: %v", err)
	}
}

// Otro tenant en el contexto: el doble lo rechaza (RLS en pg); sin tenant,
// ErrSinTenant.
func TestUsuarios_SinTenant(t *testing.T) {
	e := nuevoEscenario(t)
	if _, err := e.s.CrearUsuario(t.Context(), admin, vendedor("a@b.pe")); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatalf("%v", err)
	}
	for _, f := range []func(context.Context, aplicacion.Actor, string) error{
		e.s.ActivarUsuario, e.s.DesactivarUsuario, e.s.ReenviarInvitacion, e.s.RestablecerMfa,
	} {
		if err := f(t.Context(), admin, "x"); !errors.Is(err, aplicacion.ErrSinTenant) {
			t.Fatalf("%v", err)
		}
	}
	if _, err := e.s.ModificarUsuario(t.Context(), admin, "x", 1, dominio.DatosUsuario{}); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatalf("%v", err)
	}
}

func mapsValues[K comparable, V any](m map[K]V) func(func(V) bool) {
	return func(yield func(V) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}
