// Package identidad implementa aplicacion.IdentidadPort: el adaptador de la
// Admin API de Keycloak está en identidad/keycloak; aquí, el doble en memoria
// de las pruebas de aplicación e integración (sin IdP real).
package identidad

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Cuenta: usuario del realm en el doble.
type Cuenta struct {
	ID, Email, Op string
	Habilitado    bool
	Pendiente     bool                   // invitación sin completar
	OTP           bool                   // tiene credencial OTP
	Empresas      map[uuid.UUID][]string // membresías → roles (grupos rol-*)
	Invitaciones  int                    // correos de acciones enviados
	TOTPPedido    bool                   // la última invitación pidió CONFIGURE_TOTP
	Sesiones      int                    // veces que se cerraron sus sesiones
}

// Memoria es el doble del IdP. Fallo, si no es nil, hace fallar cada
// llamada; FallarEn hace fallar solo una operación (nombre del método).
type Memoria struct {
	mu             sync.Mutex
	mfa            map[string]bool
	organizaciones map[uuid.UUID]bool
	cuentas        map[string]*Cuenta
	sinGrupo       map[uuid.UUID][]string // roles sin grupo rol-* por tenant
	sinOrg         map[uuid.UUID]bool     // tenants sin organización (QuitarOrganizacion)
	fallos         map[string]error
	orgs           map[string]aplicacion.OrganizacionIdP // alta (T9): alias → organización
	grupos         map[uuid.UUID][]string                // alta (T9): grupos rol-* creados
	llamadas       int
	Fallo          error
}

var _ aplicacion.IdentidadPort = (*Memoria)(nil)

// NuevaMemoria crea el doble vacío (todas las organizaciones con sus seis
// grupos rol-*).
func NuevaMemoria() *Memoria {
	return &Memoria{
		mfa: map[string]bool{}, organizaciones: map[uuid.UUID]bool{}, cuentas: map[string]*Cuenta{},
		sinGrupo: map[uuid.UUID][]string{}, sinOrg: map[uuid.UUID]bool{}, fallos: map[string]error{},
	}
}

// QuitarOrganizacion simula un tenant sin organización en el IdP.
func (m *Memoria) QuitarOrganizacion(tenantID uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sinOrg[tenantID] = true
}

// Modificar cambia un usuario como lo haría alguien en la consola del IdP
// (reconciliador, T7).
func (m *Memoria) Modificar(id string, fn func(c *Cuenta)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.cuentas[id]; ok {
		fn(c)
	}
}

// FallarEn hace fallar la operación (nombre del método del puerto) con err;
// nil la restablece.
func (m *Memoria) FallarEn(operacion string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		delete(m.fallos, operacion)
		return
	}
	m.fallos[operacion] = err
}

// QuitarGrupo simula una organización sin el grupo rol-<rol>.
func (m *Memoria) QuitarGrupo(tenantID uuid.UUID, rol string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sinGrupo[tenantID] = append(m.sinGrupo[tenantID], rol)
}

// Sembrar crea un usuario existente del realm (habilitado, invitación
// completada) con sus empresas y roles. Devuelve su id.
func (m *Memoria) Sembrar(email string, empresas map[uuid.UUID][]string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := uuid.NewString()
	c := &Cuenta{ID: id, Email: email, Habilitado: true, Empresas: map[uuid.UUID][]string{}}
	for t, roles := range empresas {
		c.Empresas[t] = slices.Clone(roles)
	}
	m.cuentas[id] = c
	return id
}

// Cuenta devuelve una copia del usuario.
func (m *Memoria) Cuenta(id string) (Cuenta, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cuentas[id]
	if !ok {
		return Cuenta{}, false
	}
	cp := *c
	cp.Empresas = map[uuid.UUID][]string{}
	for t, roles := range c.Empresas {
		cp.Empresas[t] = slices.Clone(roles)
	}
	return cp, true
}

// CuentaPorEmail devuelve una copia del usuario con ese email.
func (m *Memoria) CuentaPorEmail(email string) (Cuenta, bool) {
	m.mu.Lock()
	id := m.idPorEmail(email)
	m.mu.Unlock()
	return m.Cuenta(id)
}

// Cuentas: número de usuarios del realm.
func (m *Memoria) Cuentas() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.cuentas)
}

func (m *Memoria) inicio(ctx context.Context, operacion string) error {
	m.llamadas++
	if m.Fallo != nil {
		return m.Fallo
	}
	if err := m.fallos[operacion]; err != nil {
		return err
	}
	return ctx.Err()
}

func (m *Memoria) cuenta(id string) (*Cuenta, error) {
	c, ok := m.cuentas[id]
	if !ok {
		return nil, fmt.Errorf("usuario %s: %w", id, dominio.ErrNoEncontrado)
	}
	return c, nil
}

func (m *Memoria) idPorEmail(email string) string {
	for id, c := range m.cuentas {
		if c.Email == email {
			return id
		}
	}
	return ""
}

// FijarMfaRequerido guarda el atributo del usuario.
func (m *Memoria) FijarMfaRequerido(ctx context.Context, usuario string, requerido bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "FijarMfaRequerido"); err != nil {
		return err
	}
	m.mfa[usuario] = requerido
	return nil
}

// FijarMfaOrganizacion guarda el atributo de la organización.
func (m *Memoria) FijarMfaOrganizacion(ctx context.Context, tenantID uuid.UUID, obligatorio bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "FijarMfaOrganizacion"); err != nil {
		return err
	}
	m.organizaciones[tenantID] = obligatorio
	return nil
}

// RolesSinGrupo devuelve los roles marcados con QuitarGrupo.
func (m *Memoria) RolesSinGrupo(ctx context.Context, tenantID uuid.UUID, roles []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "RolesSinGrupo"); err != nil {
		return nil, err
	}
	var faltan []string
	for _, r := range roles {
		if slices.Contains(m.sinGrupo[tenantID], r) {
			faltan = append(faltan, r)
		}
	}
	return faltan, nil
}

// CrearUsuario crea la cuenta (pendiente de invitación).
func (m *Memoria) CrearUsuario(ctx context.Context, u aplicacion.UsuarioIdP) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "CrearUsuario"); err != nil {
		return "", err
	}
	if m.idPorEmail(u.Email) != "" {
		return "", aplicacion.ErrEmailEnIdP
	}
	id := uuid.NewString()
	m.cuentas[id] = &Cuenta{ID: id, Email: u.Email, Op: u.Op, Habilitado: true, Pendiente: true, Empresas: map[uuid.UUID][]string{}}
	m.mfa[id] = u.MfaRequerido
	return id, nil
}

// BuscarPorEmail devuelve el id o dominio.ErrNoEncontrado.
func (m *Memoria) BuscarPorEmail(ctx context.Context, email string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "BuscarPorEmail"); err != nil {
		return "", err
	}
	if id := m.idPorEmail(email); id != "" {
		return id, nil
	}
	return "", dominio.ErrNoEncontrado
}

// BorrarUsuarioCreado borra la cuenta si la creó op; si la creó otra →
// aplicacion.ErrOtraOperacion.
func (m *Memoria) BorrarUsuarioCreado(ctx context.Context, id, op string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "BorrarUsuarioCreado"); err != nil {
		return err
	}
	c, ok := m.cuentas[id]
	switch {
	case !ok:
	case c.Op != op:
		return aplicacion.ErrOtraOperacion
	default:
		delete(m.cuentas, id)
		delete(m.mfa, id)
	}
	return nil
}

// AgregarMiembro agrega la membresía (sin roles).
func (m *Memoria) AgregarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "AgregarMiembro"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	if _, ok := c.Empresas[tenantID]; !ok {
		c.Empresas[tenantID] = []string{}
	}
	return nil
}

// QuitarMiembro quita la membresía.
func (m *Memoria) QuitarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "QuitarMiembro"); err != nil {
		return err
	}
	if c, ok := m.cuentas[id]; ok {
		delete(c.Empresas, tenantID)
	}
	return nil
}

// CambiarRoles agrega y quita roles de la empresa (exige membresía).
func (m *Memoria) CambiarRoles(ctx context.Context, tenantID uuid.UUID, id string, agregar, quitar []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "CambiarRoles"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	roles, ok := c.Empresas[tenantID]
	roles = slices.Clone(roles)
	if !ok && len(agregar) > 0 {
		return fmt.Errorf("memoria: %s no es miembro de %s", id, tenantID)
	}
	for _, r := range agregar {
		if slices.Contains(m.sinGrupo[tenantID], r) {
			return fmt.Errorf("%w: %s", aplicacion.ErrRolSinGrupo, r)
		}
		if !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	roles = slices.DeleteFunc(roles, func(r string) bool { return slices.Contains(quitar, r) })
	if ok || len(roles) > 0 {
		c.Empresas[tenantID] = roles
	}
	return nil
}

// EnviarInvitacion cuenta el correo.
func (m *Memoria) EnviarInvitacion(ctx context.Context, id string, totp bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "EnviarInvitacion"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	c.Invitaciones++
	c.TOTPPedido = totp
	return nil
}

// EstadoUsuario devuelve habilitado y pendiente.
func (m *Memoria) EstadoUsuario(ctx context.Context, id string) (aplicacion.EstadoIdP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "EstadoUsuario"); err != nil {
		return aplicacion.EstadoIdP{}, err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return aplicacion.EstadoIdP{}, err
	}
	return aplicacion.EstadoIdP{Habilitado: c.Habilitado, Pendiente: c.Pendiente}, nil
}

// Habilitar fija enabled.
func (m *Memoria) Habilitar(ctx context.Context, id string, habilitado bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "Habilitar"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	c.Habilitado = habilitado
	return nil
}

// CerrarSesiones cuenta el cierre.
func (m *Memoria) CerrarSesiones(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "CerrarSesiones"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	c.Sesiones++
	return nil
}

// EmpresasDelUsuario devuelve las membresías.
func (m *Memoria) EmpresasDelUsuario(ctx context.Context, id string) ([]uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "EmpresasDelUsuario"); err != nil {
		return nil, err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return nil, err
	}
	return slices.Collect(maps.Keys(c.Empresas)), nil
}

// RestablecerOTP borra el OTP.
func (m *Memoria) RestablecerOTP(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "RestablecerOTP"); err != nil {
		return err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return err
	}
	c.OTP = false
	return nil
}

// MfaRequerido devuelve el atributo del usuario y si se fijó.
func (m *Memoria) MfaRequerido(usuario string) (valor, fijado bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	valor, fijado = m.mfa[usuario]
	return valor, fijado
}

// MfaOrganizacion devuelve el atributo de la organización y si se fijó.
func (m *Memoria) MfaOrganizacion(tenantID uuid.UUID) (valor, fijado bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	valor, fijado = m.organizaciones[tenantID]
	return valor, fijado
}

// Llamadas: número de llamadas recibidas (también las fallidas).
func (m *Memoria) Llamadas() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.llamadas
}

// MiembrosOrganizacion: cuentas con membresía en el tenant y sus roles.
func (m *Memoria) MiembrosOrganizacion(ctx context.Context, tenantID uuid.UUID) ([]dominio.MiembroIdP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "MiembrosOrganizacion"); err != nil {
		return nil, err
	}
	if m.sinOrg[tenantID] {
		return nil, fmt.Errorf("organización del tenant %s: %w", tenantID, dominio.ErrNoEncontrado)
	}
	var out []dominio.MiembroIdP
	for _, id := range slices.Sorted(maps.Keys(m.cuentas)) {
		c := m.cuentas[id]
		if roles, ok := c.Empresas[tenantID]; ok {
			out = append(out, dominio.MiembroIdP{ID: c.ID, Email: c.Email, Habilitado: c.Habilitado, Roles: slices.Clone(roles)})
		}
	}
	return out, nil
}
