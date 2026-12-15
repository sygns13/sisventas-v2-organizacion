// Package aplicacion: casos de uso y puertos de Organización (hexagonal,
// 01-plataforma design §6). T4: empresa y establecimientos.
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
