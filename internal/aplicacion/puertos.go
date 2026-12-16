// Package aplicacion: casos de uso y puertos de Organización (hexagonal,
// 01-plataforma design §6). T4: empresa y establecimientos; T5: tasas,
// módulos y preferencias.
package aplicacion

import (
	"context"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Repositorio abre transacciones del tenant del contexto (RLS, ADR-005).
// Los cambios, la auditoría y el outbox van en la misma transacción
// (ADR-015): o se guardan todos o ninguno.
type Repositorio interface {
	EnTx(ctx context.Context, fn func(tx Tx) error) error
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

	Auditar(ctx context.Context, a Auditoria) error
	Publicar(ctx context.Context, e Evento) error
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

// IdentidadPort aísla las llamadas al IdP (design §4). El adaptador de
// Keycloak llega en T6; hasta entonces, un doble en memoria. Las operaciones
// son idempotentes (fijan un valor): reintentarlas es seguro.
type IdentidadPort interface {
	// FijarMfaRequerido fija el atributo de usuario mfa_requerido (R48, R54).
	FijarMfaRequerido(ctx context.Context, usuario string, requerido bool) error
	// FijarMfaOrganizacion fija el atributo informativo mfa_obligatorio_admins
	// de la organización del tenant (R46): KC no condiciona el MFA por él.
	FijarMfaOrganizacion(ctx context.Context, tenantID uuid.UUID, obligatorio bool) error
}
