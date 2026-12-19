package pg

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Tenants: ids de todas las empresas (empresas_ids(), SECURITY DEFINER:
// organizacion_app no ve otros tenants; 00005). Sin tenant en el contexto.
func (r *Repositorio) Tenants(ctx context.Context) ([]uuid.UUID, error) {
	return sqlc.New(r.pool).EmpresasIDs(ctx)
}

func (t *txPG) Establecimientos(ctx context.Context) ([]dominio.Establecimiento, error) {
	filas, err := t.q.Establecimientos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Establecimiento, 0, len(filas))
	for _, f := range filas {
		out = append(out, establecimiento(sqlc.EstablecimientoDomicilioFiscalRow(f)))
	}
	return out, nil
}

func (t *txPG) UsuariosEmpresa(ctx context.Context) ([]dominio.UsuarioEmpresa, error) {
	filas, err := t.q.UsuariosEmpresa(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.UsuarioEmpresa, 0, len(filas))
	for _, f := range filas {
		ids := f.EstablecimientoIds
		if f.TodosEstablecimientos {
			ids = []uuid.UUID{}
		}
		out = append(out, dominio.UsuarioEmpresa{
			ID: f.ID, Nombres: f.Nombres, Apellidos: f.Apellidos, Roles: dominio.OrdenarRoles(f.Roles),
			Establecimientos: dominio.Asignacion{Todos: f.TodosEstablecimientos, IDs: ids},
			Estado:           f.Estado, Version: int(f.Version),
		})
	}
	return out, nil
}

func (t *txPG) UsuariosConciliables(ctx context.Context) ([]aplicacion.UsuarioConciliable, error) {
	filas, err := t.q.UsuariosConciliables(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]aplicacion.UsuarioConciliable, 0, len(filas))
	for _, f := range filas {
		out = append(out, aplicacion.UsuarioConciliable{
			ID: f.ID, Email: f.Email, Estado: f.Estado, Roles: f.Roles, Version: int(f.Version),
			ActualizadoEn: f.ActualizadoEn,
		})
	}
	return out, nil
}

// claveReconciliador: clave del advisory lock del ciclo de reconciliación
// (una sola réplica del servicio reconcilia a la vez; design §6.4).
const claveReconciliador int64 = 0x6f72675f72636e // "org_rcn"

// ConBloqueo ejecuta fn con el advisory lock de sesión del reconciliador,
// en una conexión propia mientras dure fn; ok = false (sin ejecutar fn) si
// otra sesión lo tiene. Si la conexión se corta, PostgreSQL suelta el
// bloqueo.
func (r *Repositorio) ConBloqueo(ctx context.Context, fn func(ctx context.Context) error) (bool, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", claveReconciliador).Scan(&ok); err != nil || !ok {
		return false, err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, "SELECT pg_advisory_unlock($1)", claveReconciliador); err != nil {
			// No devolver al pool una conexión que quizá conserva el bloqueo.
			_ = conn.Conn().Close(uctx)
		}
	}()
	return true, fn(ctx)
}
