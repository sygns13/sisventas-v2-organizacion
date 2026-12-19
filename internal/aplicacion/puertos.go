// Package aplicacion: casos de uso y puertos de Organización (hexagonal,
// 01-plataforma design §6). T4: empresa y establecimientos; T5: tasas,
// módulos y preferencias; T6: usuarios de la empresa.
package aplicacion

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Repositorio abre transacciones del tenant del contexto (RLS, ADR-005).
// Los cambios, la auditoría y el outbox van en la misma transacción
// (ADR-015): o se guardan todos o ninguno.
type Repositorio interface {
	EnTx(ctx context.Context, fn func(tx Tx) error) error
	// Tenants: ids de todas las empresas, sin tenant en el contexto
	// (reconciliador y SolicitarSnapshots "todos"; T7).
	Tenants(ctx context.Context) ([]uuid.UUID, error)
}

// Tx son las operaciones disponibles dentro de una transacción. Las
// lecturas "ParaActualizar" bloquean la fila (FOR UPDATE). Las que no
// encuentran la fila devuelven dominio.ErrNoEncontrado.
type Tx interface {
	// EmpresaParaActualizar bloquea la empresa del tenant: serializa los
	// comandos de configuración (ORG-R5, unicidades, versión).
	EmpresaParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Empresa, error)
	GuardarEmpresa(ctx context.Context, e dominio.Empresa, actor string) error
	ExisteUbigeo(ctx context.Context, ubigeo string) (bool, error)

	EstablecimientoParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Establecimiento, error)
	// DomicilioFiscal devuelve el establecimiento 0000, si existe.
	DomicilioFiscal(ctx context.Context) (*dominio.Establecimiento, error)
	Duplicados(ctx context.Context, d dominio.DatosEstablecimiento, excluir uuid.UUID) (Duplicados, error)
	PuntosVentaActivos(ctx context.Context) (int, error)
	InsertarEstablecimiento(ctx context.Context, e dominio.Establecimiento, actor string) error
	GuardarEstablecimiento(ctx context.Context, e dominio.Establecimiento, actor string) error

	// Tasas devuelve todas las tasas del tenant (estado completo del evento y
	// validación de vigencias). InsertarTasa y GuardarTasa traducen la
	// restricción EXCLUDE a dominio.ErrSolapeVigencia o
	// dominio.ErrPredeterminadaDuplicada.
	Tasas(ctx context.Context) ([]dominio.TasaImpuesto, error)
	TasaParaActualizar(ctx context.Context, id uuid.UUID) (dominio.TasaImpuesto, error)
	InsertarTasa(ctx context.Context, t dominio.TasaImpuesto, actor string) error
	GuardarTasa(ctx context.Context, t dominio.TasaImpuesto) error
	FijarVersionTasas(ctx context.Context, empresa uuid.UUID, version int) error

	// Modulos devuelve el estado (un módulo sin fila está deshabilitado).
	Modulos(ctx context.Context) (dominio.EstadoModulos, error)
	GuardarModulos(ctx context.Context, e dominio.EstadoModulos, actor string) error
	FijarVersionModulos(ctx context.Context, empresa uuid.UUID, version int) error

	// Preferencias bloquea la fila; sin fila devuelve las predeterminadas.
	Preferencias(ctx context.Context) (dominio.Preferencias, error)
	GuardarPreferencias(ctx context.Context, p dominio.Preferencias, actor string) error
	// AdministradoresEmpresa: ids (sub del IdP) de los empresa-owner y
	// empresa-admin de la empresa que existen en el IdP.
	AdministradoresEmpresa(ctx context.Context) ([]string, error)
	// MfaRequerido: el usuario es owner/admin en alguna empresa con MFA
	// obligatorio (R54). Ve los cambios de esta transacción.
	MfaRequerido(ctx context.Context, usuario string) (bool, error)

	// TipoDocumento: tipo activo del catálogo SUNAT 06; nil si no existe.
	TipoDocumento(ctx context.Context, codigo string) (*dominio.TipoDocumento, error)
	// EstablecimientosExistentes devuelve, de ids, los que existen en el tenant.
	EstablecimientosExistentes(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)
	// UsuarioDuplicado: email o documento ya usados por otro usuario del
	// tenant (sin contar los FALLIDO). excluir: id del propio usuario.
	UsuarioDuplicado(ctx context.Context, email string, tipo, numero *string, excluir string) (DuplicadosUsuario, error)
	// InsertarUsuario guarda el alta PENDIENTE_IDP (sin establecimientos).
	InsertarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error
	// ConfirmarUsuario cambia el id de la operación por el sub del IdP y
	// guarda el estado y los establecimientos (design §6.2).
	ConfirmarUsuario(ctx context.Context, op string, u dominio.UsuarioEmpresa, actor string) error
	// MarcarUsuarioFallido: alta compensada (libera el email y el documento).
	MarcarUsuarioFallido(ctx context.Context, op string) error
	// UsuarioParaActualizar bloquea el usuario y trae sus establecimientos.
	UsuarioParaActualizar(ctx context.Context, id string) (dominio.UsuarioEmpresa, error)
	// GuardarUsuario guarda perfil, roles, estado y establecimientos.
	GuardarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error
	// OwnersActivos: empresa-owner INVITADO o ACTIVO del tenant (ORG-R5).
	OwnersActivos(ctx context.Context) (int, error)

	// Establecimientos: todos los del tenant (estado completo, T7).
	Establecimientos(ctx context.Context) ([]dominio.Establecimiento, error)
	// UsuariosEmpresa: los que existen en el IdP (INVITADO, ACTIVO e
	// INACTIVO), con sus establecimientos (estado completo, T7).
	UsuariosEmpresa(ctx context.Context) ([]dominio.UsuarioEmpresa, error)
	// UsuariosConciliables: los no FALLIDO, para comparar con el IdP (§6.4).
	UsuariosConciliables(ctx context.Context) ([]UsuarioConciliable, error)

	Auditar(ctx context.Context, a Auditoria) error
	Publicar(ctx context.Context, e Evento) error
}

// UsuarioConciliable: lo que el reconciliador lee de usuarios_empresa.
type UsuarioConciliable struct {
	ID, Email, Estado string
	Roles             []string
	Version           int
	ActualizadoEn     time.Time
}

// DuplicadosUsuario: qué datos del usuario ya usa otro del tenant.
type DuplicadosUsuario struct {
	Email, Documento bool
}

// Duplicados: qué datos del establecimiento ya usa otro del tenant (L3).
type Duplicados struct {
	Nombre, Codigo, CodigoSunat bool
}

// Auditoria es un registro de ORG-R8 (quién, qué, antes, después).
type Auditoria struct {
	Actor     string
	Accion    string
	Entidad   string
	EntidadID string
	Antes     any // nil en el alta
	Despues   any
}

// Evento de dominio para el outbox (estado completo del agregado, design §5).
type Evento struct {
	Tipo     string
	Agregado uuid.UUID
	Version  int
	Data     any
}

// IdentidadPort aísla las llamadas al IdP (design §4): adaptador de la Admin
// API de Keycloak (internal/adaptadores/identidad/keycloak) y doble en
// memoria (identidad.Memoria) para las pruebas de aplicación. tenantID es el
// alias de la organización (R46); id, el sub del usuario. El caso de uso
// valida antes de cada llamada que el usuario destino sea del tenant (R47).
// Todas son idempotentes salvo CrearUsuario.
type IdentidadPort interface {
	// FijarMfaRequerido fija el atributo de usuario mfa_requerido (R48, R54).
	FijarMfaRequerido(ctx context.Context, usuario string, requerido bool) error
	// FijarMfaOrganizacion fija el atributo informativo mfa_obligatorio_admins
	// de la organización del tenant (R46): KC no condiciona el MFA por él.
	FijarMfaOrganizacion(ctx context.Context, tenantID uuid.UUID, obligatorio bool) error

	// RolesSinGrupo devuelve los roles sin grupo rol-<rol> en la organización.
	RolesSinGrupo(ctx context.Context, tenantID uuid.UUID, roles []string) ([]string, error)
	// CrearUsuario crea el usuario habilitado con los atributos creado_por_op
	// y mfa_requerido. ErrEmailEnIdP si el email ya existe en el realm.
	CrearUsuario(ctx context.Context, u UsuarioIdP) (string, error)
	// BuscarPorEmail devuelve el id del usuario del realm con ese email, o
	// dominio.ErrNoEncontrado.
	BuscarPorEmail(ctx context.Context, email string) (string, error)
	// BorrarUsuarioCreado borra el usuario solo si lo creó la operación op
	// (atributo creado_por_op; compensación, design §6.2). Si existe y no lo
	// creó op → ErrOtraOperacion; si no existe → nil.
	BorrarUsuarioCreado(ctx context.Context, id, op string) error
	// AgregarMiembro y QuitarMiembro: membresía en la organización del tenant.
	AgregarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error
	QuitarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error
	// CambiarRoles agrega y quita al usuario de los grupos rol-<rol> de la
	// organización (roles por empresa, R54). Un grupo que falta al agregar →
	// ErrRolSinGrupo.
	CambiarRoles(ctx context.Context, tenantID uuid.UUID, id string, agregar, quitar []string) error
	// EnviarInvitacion: correo de acciones requeridas (VERIFY_EMAIL,
	// UPDATE_PASSWORD y, si totp, CONFIGURE_TOTP).
	EnviarInvitacion(ctx context.Context, id string, totp bool) error
	// EstadoUsuario: habilitado y si tiene pendiente la invitación.
	EstadoUsuario(ctx context.Context, id string) (EstadoIdP, error)
	// Habilitar fija enabled.
	Habilitar(ctx context.Context, id string, habilitado bool) error
	// CerrarSesiones revoca las sesiones y refresh tokens del usuario.
	CerrarSesiones(ctx context.Context, id string) error
	// EmpresasDelUsuario: tenants (alias) de las organizaciones del usuario.
	EmpresasDelUsuario(ctx context.Context, id string) ([]uuid.UUID, error)
	// RestablecerOTP borra las credenciales OTP y agrega CONFIGURE_TOTP.
	RestablecerOTP(ctx context.Context, id string) error
	// MiembrosOrganizacion: miembros de la organización del tenant con sus
	// roles en ella (grupos rol-*; reconciliador, design §6.4). Sin
	// organización → dominio.ErrNoEncontrado.
	MiembrosOrganizacion(ctx context.Context, tenantID uuid.UUID) ([]dominio.MiembroIdP, error)
}

// Errores del IdP que el caso de uso distingue (el resto → ErrIdentidad, 503).
var (
	// ErrEmailEnIdP: el email ya existe en el realm (R58).
	ErrEmailEnIdP = errors.New("identidad: el email ya existe en el realm")
	// ErrRolSinGrupo: la organización no tiene el grupo rol-<rol> (422).
	ErrRolSinGrupo = errors.New("identidad: falta el grupo del rol en la organización")
	// ErrOtraOperacion: BorrarUsuarioCreado sobre un usuario que no creó
	// esa operación (ya existía, R58): no se borra.
	ErrOtraOperacion = errors.New("identidad: el usuario no lo creó esta operación")
)

// UsuarioIdP: datos del alta en el IdP (username = email, IDN-R5).
type UsuarioIdP struct {
	Email, Nombres, Apellidos string
	Op                        string // creado_por_op
	MfaRequerido              bool
}

// EstadoIdP: lo que el caso de uso necesita del usuario en el IdP.
type EstadoIdP struct {
	Habilitado bool
	// Pendiente: no completó la invitación (acciones VERIFY_EMAIL o
	// UPDATE_PASSWORD pendientes).
	Pendiente bool
}

// Notificador envía el correo de aviso al usuario existente que se agrega a
// otra empresa (R58; SMTP, decisión de T6). Es el mejor esfuerzo: corre
// después del commit y su fallo no deshace el alta.
type Notificador interface {
	AvisarAltaEmpresa(ctx context.Context, email, empresa string) error
}
