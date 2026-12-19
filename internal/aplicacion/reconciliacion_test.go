package aplicacion_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func tiposSinResolver(r aplicacion.Reporte) []string {
	var out []string
	for _, d := range r.SinResolver {
		out = append(out, d.Tipo)
	}
	slices.Sort(out)
	return out
}

func reconciliar(t *testing.T, e *escenario) aplicacion.Reporte {
	t.Helper()
	s := aplicacion.NuevoServicio(e.m, e.idp, aplicacion.ConReloj(reloj))
	r, err := s.Reconciliar(t.Context(), []uuid.UUID{e.tid})
	if err != nil {
		t.Fatal(err)
	}
	if r.Tenants != 1 {
		t.Fatalf("tenants %d", r.Tenants)
	}
	return r
}

// Un rol cambiado a mano en la consola del IdP se copia a usuarios_empresa
// con auditoría, evento y mfa_requerido recalculado; el segundo ciclo no
// encuentra nada (idempotente).
func TestReconciliar_RolCambiadoEnElIdP(t *testing.T) {
	e := nuevoEscenario(t)
	e.m.prefs = new(dominio.PreferenciasPredeterminadas())
	e.m.prefs.MfaObligatorioAdmins = true
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	id := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(id, func(c *identidad.Cuenta) { c.Empresas[e.tid] = []string{dominio.RolCajero, dominio.RolAdmin} })

	r := reconciliar(t, e)
	u := e.m.usuarios[id]
	if !slices.Equal(u.Roles, []string{dominio.RolAdmin, dominio.RolCajero}) || u.Version != 2 {
		t.Fatalf("usuario %+v", u)
	}
	if r.Usuarios != 1 || r.Corregidos[dominio.CampoRoles] != 1 || len(r.SinResolver) != 0 {
		t.Fatalf("reporte %+v", r)
	}
	if !slices.Equal(e.tipos(), []string{aplicacion.TipoUsuarioEmpresaActualizado}) || e.m.eventos[0].Version != 2 {
		t.Fatalf("eventos %+v", e.m.eventos)
	}
	a := e.m.auditoria[0]
	if a.Actor != aplicacion.ActorReconciliador || a.Accion != aplicacion.AccionReconciliar || a.EntidadID != id {
		t.Fatalf("auditoría %+v", a)
	}
	if v, fijado := e.idp.MfaRequerido(id); !fijado || !v {
		t.Fatal("al pasar a admin con MFA obligatorio, mfa_requerido = true (R48)")
	}
	if r := reconciliar(t, e); r.Usuarios != 0 || len(e.m.eventos) != 1 {
		t.Fatalf("segundo ciclo: %+v, eventos %d", r, len(e.m.eventos))
	}
}

func TestReconciliar_Estados(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	invitado := e.sembrarUsuario("inv@empresa.pe", dominio.EstadoInvitado, dominio.RolVendedor)
	pendiente := e.sembrarUsuario("pend@empresa.pe", dominio.EstadoInvitado, dominio.RolVendedor)
	e.idp.Modificar(pendiente, func(c *identidad.Cuenta) { c.Pendiente = true })
	deshabilitado := e.sembrarUsuario("des@empresa.pe", dominio.EstadoActivo, dominio.RolCajero)
	e.idp.Modificar(deshabilitado, func(c *identidad.Cuenta) { c.Habilitado = false })
	// INACTIVO aquí, habilitado por otra empresa y sin grupos en esta: normal.
	inactivo := e.sembrarUsuario("inac@empresa.pe", dominio.EstadoInactivo, dominio.RolCajero)
	e.idp.Modificar(inactivo, func(c *identidad.Cuenta) { c.Empresas[e.tid] = nil })

	r := reconciliar(t, e)
	if e.m.usuarios[invitado].Estado != dominio.EstadoActivo || e.m.usuarios[pendiente].Estado != dominio.EstadoInvitado {
		t.Fatal("INVITADO que completó la invitación → ACTIVO; el pendiente sigue INVITADO")
	}
	if u := e.m.usuarios[deshabilitado]; u.Estado != dominio.EstadoInactivo || !slices.Equal(u.Roles, []string{dominio.RolCajero}) {
		t.Fatalf("deshabilitado en el IdP → INACTIVO con sus roles: %+v", u)
	}
	if u := e.m.usuarios[inactivo]; u.Version != 1 {
		t.Fatalf("INACTIVO sin grupos no cambia: %+v", u)
	}
	if r.Usuarios != 2 || r.Corregidos[dominio.CampoEstado] != 2 || len(r.SinResolver) != 0 {
		t.Fatalf("reporte %+v", r)
	}
	tipos := e.tipos()
	slices.Sort(tipos)
	if !slices.Equal(tipos, []string{aplicacion.TipoUsuarioEmpresaActualizado, aplicacion.TipoUsuarioEmpresaDesactivado}) {
		t.Fatalf("eventos %v", tipos)
	}
}

func TestReconciliar_Email(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	id := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(id, func(c *identidad.Cuenta) { c.Email = "ana.perez@empresa.pe" })
	choca := e.sembrarUsuario("bea@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(choca, func(c *identidad.Cuenta) {
		c.Email = "dueno@empresa.pe" // ya lo usa otro usuario de la empresa
		c.Empresas[e.tid] = []string{dominio.RolCajero}
	})

	r := reconciliar(t, e)
	if e.m.usuarios[id].Email != "ana.perez@empresa.pe" {
		t.Fatalf("email %s", e.m.usuarios[id].Email)
	}
	if u := e.m.usuarios[choca]; u.Email != "bea@empresa.pe" || !slices.Equal(u.Roles, []string{dominio.RolCajero}) {
		t.Fatalf("con el email repetido corrige el resto y conserva el email: %+v", u)
	}
	if !slices.Equal(tiposSinResolver(r), []string{aplicacion.EmailDuplicado}) || r.Corregidos[dominio.CampoEmail] != 1 {
		t.Fatalf("reporte %+v", r)
	}
}

func TestReconciliar_SinResolver(t *testing.T) {
	e := nuevoEscenario(t)
	// Sin owner: el único se quedó sin el grupo en el IdP.
	dueno := e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	e.idp.Modificar(dueno, func(c *identidad.Cuenta) { c.Empresas[e.tid] = []string{dominio.RolAdmin} })
	// Miembro del IdP sin perfil.
	e.idp.Sembrar("extra@empresa.pe", map[uuid.UUID][]string{e.tid: {dominio.RolVendedor}})
	// Alta en curso: miembro del IdP cuyo perfil aún tiene el id de la operación (no se reporta).
	e.idp.Sembrar("enalta@empresa.pe", map[uuid.UUID][]string{e.tid: {dominio.RolVendedor}})
	e.m.usuarios["op-1"] = dominio.UsuarioEmpresa{ID: "op-1", Email: "EnAlta@empresa.pe", Estado: dominio.EstadoPendienteIdP, Version: 1}
	// Perfil sin membresía.
	sinMiembro := e.sembrarUsuario("fuera@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(sinMiembro, func(c *identidad.Cuenta) { delete(c.Empresas, e.tid) })
	// Rol desconocido e INACTIVO con grupos.
	raro := e.sembrarUsuario("raro@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(raro, func(c *identidad.Cuenta) { c.Empresas[e.tid] = []string{dominio.RolVendedor, "supervisor"} })
	e.sembrarUsuario("inac@empresa.pe", dominio.EstadoInactivo, dominio.RolCajero)

	r := reconciliar(t, e)
	want := []string{aplicacion.InactivoConRoles, aplicacion.MiembroSinPerfil, aplicacion.PerfilSinMiembro,
		aplicacion.RolDesconocido, aplicacion.EmpresaSinOwner}
	slices.Sort(want)
	if got := tiposSinResolver(r); !slices.Equal(got, want) {
		t.Fatalf("sin resolver %v, se esperaba %v", got, want)
	}
	if u := e.m.usuarios[raro]; u.Version != 1 || !slices.Equal(u.Roles, []string{dominio.RolVendedor}) {
		t.Fatalf("el rol desconocido no se copia: %+v", u)
	}
	if u := e.m.usuarios[sinMiembro]; u.Version != 1 {
		t.Fatalf("perfil sin membresía no se toca: %+v", u)
	}
	if u := e.m.usuarios[dueno]; !slices.Equal(u.Roles, []string{dominio.RolAdmin}) {
		t.Fatalf("el IdP manda en los roles aunque deje a la empresa sin owner: %+v", u)
	}
	if e.m.usuarios["op-1"].Estado != dominio.EstadoPendienteIdP || r.Corregidos[aplicacion.AltaFallida] != 0 {
		t.Fatal("un alta reciente no se toca")
	}
}

// Altas PENDIENTE_IDP huérfanas (más viejas que PendienteAntiguo, design
// §6.2): se borra del IdP solo el usuario que creó esa operación y el alta
// queda FALLIDO.
func TestReconciliar_AltaHuerfana(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	pendiente := func(op, email string) {
		e.m.usuarios[op] = dominio.UsuarioEmpresa{ID: op, Email: email, Roles: []string{dominio.RolVendedor},
			Estado: dominio.EstadoPendienteIdP, Version: 1}
	}
	creado := e.idp.Sembrar("creado@empresa.pe", map[uuid.UUID][]string{e.tid: {dominio.RolVendedor}})
	e.idp.Modificar(creado, func(c *identidad.Cuenta) { c.Op = "op-1" })
	pendiente("op-1", "creado@empresa.pe")
	existente := e.idp.Sembrar("existe@empresa.pe", map[uuid.UUID][]string{uuid.New(): {dominio.RolCajero}}) // R58
	pendiente("op-2", "Existe@empresa.pe")
	pendiente("op-3", "nunca@empresa.pe") // no llegó al IdP

	tarde := aplicacion.ConReloj(func() time.Time { return reloj().Add(time.Hour) })
	r, err := aplicacion.NuevoServicio(e.m, e.idp, tarde).Reconciliar(t.Context(), nil)
	if err != nil || r.Corregidos[aplicacion.AltaFallida] != 3 || r.Usuarios != 0 || len(r.SinResolver) != 0 {
		t.Fatalf("%v %+v", err, r)
	}
	for _, op := range []string{"op-1", "op-2", "op-3"} {
		if e.m.usuarios[op].Estado != dominio.EstadoFallido {
			t.Errorf("%s: %s", op, e.m.usuarios[op].Estado)
		}
	}
	if _, ok := e.idp.Cuenta(creado); ok {
		t.Fatal("el usuario creado por la operación se borra del IdP")
	}
	if _, ok := e.idp.Cuenta(existente); !ok {
		t.Fatal("un usuario que ya existía no se borra")
	}
	if len(e.tipos()) != 0 {
		t.Fatalf("un alta fallida no publica: %v", e.tipos())
	}

	// IdP caído: se reporta y el alta sigue PENDIENTE_IDP para el próximo ciclo.
	pendiente("op-4", "otra@empresa.pe")
	e.idp.FallarEn("BuscarPorEmail", errors.New("IdP caído"))
	r, err = aplicacion.NuevoServicio(e.m, e.idp, tarde).Reconciliar(t.Context(), nil)
	if err != nil || !slices.Equal(tiposSinResolver(r), []string{aplicacion.ErrorReconciliar}) ||
		e.m.usuarios["op-4"].Estado != dominio.EstadoPendienteIdP {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestReconciliar_SinOrganizacionYErrores(t *testing.T) {
	e := nuevoEscenario(t)
	e.idp.QuitarOrganizacion(e.tid)
	if r := reconciliar(t, e); !slices.Equal(tiposSinResolver(r), []string{aplicacion.SinOrganizacion}) {
		t.Fatalf("reporte %+v", r)
	}

	mm, _, a, b := dosTenants(t)
	idp := identidad.NuevaMemoria()
	idp.FallarEn("MiembrosOrganizacion", errors.New("IdP caído"))
	s := aplicacion.NuevoServicio(mm, idp, aplicacion.ConReloj(reloj))
	r, err := s.Reconciliar(t.Context(), nil)
	if err != nil || r.Tenants != 2 || len(r.SinResolver) != 2 {
		t.Fatalf("el fallo de un tenant se reporta y sigue con los demás: %v %+v", err, r)
	}
	for i, tid := range []uuid.UUID{a, b} {
		if d := r.SinResolver[i]; d.Tenant != tid || d.Tipo != aplicacion.ErrorReconciliar {
			t.Fatalf("diferencia %+v", d)
		}
	}
	if _, err := s.Reconciliar(t.Context(), []uuid.UUID{uuid.New()}); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("tenant inexistente: %v", err)
	}
}

// carrera simula un comando que cambia al usuario entre la lectura y la
// corrección: el reconciliador no lo pisa.
type carrera struct {
	*memoria
	n     int
	antes func()
}

func (c *carrera) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	if c.n++; c.n == 2 {
		c.antes()
	}
	return c.memoria.EnTx(ctx, fn)
}

func TestReconciliar_NoPisaUnComando(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	id := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(id, func(c *identidad.Cuenta) { c.Empresas[e.tid] = []string{dominio.RolCajero} })
	repo := &carrera{memoria: e.m, antes: func() {
		u := e.m.usuarios[id]
		u.Version++ // un PUT /usuarios/{id} confirmó entre las dos lecturas
		e.m.usuarios[id] = u
	}}
	s := aplicacion.NuevoServicio(repo, e.idp, aplicacion.ConReloj(reloj))
	r, err := s.Reconciliar(e.ctx, nil)
	if err != nil || r.Usuarios != 0 || len(e.m.eventos) != 0 || !slices.Equal(e.m.usuarios[id].Roles, []string{dominio.RolVendedor}) {
		t.Fatalf("%v %+v %+v", err, r, e.m.usuarios[id])
	}
}

// El IdP falla al fijar mfa_requerido: la corrección se deshace y se reporta.
func TestReconciliar_FalloMfaRevierte(t *testing.T) {
	e := nuevoEscenario(t)
	e.sembrarUsuario("dueno@empresa.pe", dominio.EstadoActivo, dominio.RolOwner)
	id := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.idp.Modificar(id, func(c *identidad.Cuenta) { c.Empresas[e.tid] = []string{dominio.RolCajero} })
	e.idp.FallarEn("FijarMfaRequerido", errors.New("IdP caído"))
	r := reconciliar(t, e)
	if e.m.usuarios[id].Version != 1 || len(e.m.eventos) != 0 || !slices.Equal(tiposSinResolver(r), []string{aplicacion.ErrorReconciliar}) {
		t.Fatalf("%+v %+v", r, e.m.usuarios[id])
	}
}
