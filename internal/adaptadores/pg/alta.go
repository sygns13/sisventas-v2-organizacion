package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Alta implementa aplicacion.RepositorioAlta sobre el pool del rol
// organizacion_plataforma (BYPASSRLS): solo orgctl, nunca el servicio
// (design §2). Expone solo escrituras con tenant explícito y lecturas por
// RUC o id: ninguna consulta "del tenant" que dependa de RLS.
type Alta struct {
	pool *pgxpool.Pool
}

// NuevaAlta crea el repositorio del alta.
func NuevaAlta(pool *pgxpool.Pool) *Alta { return &Alta{pool: pool} }

var _ aplicacion.RepositorioAlta = (*Alta)(nil)

// claveAlta: primera clave del advisory lock de dos enteros (la segunda es
// hashtext(ruc)); otro espacio que el lock de un bigint del reconciliador.
const claveAlta = 0x4f52 // "OR"

// ConBloqueo: advisory lock de sesión por RUC mientras corre fn.
func (a *Alta) ConBloqueo(ctx context.Context, ruc string, fn func(ctx context.Context) error) (bool, error) {
	conn, err := a.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, hashtext($2))", claveAlta, ruc).Scan(&ok); err != nil || !ok {
		return false, err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(uctx, "SELECT pg_advisory_unlock($1, hashtext($2))", claveAlta, ruc)
	}()
	return true, fn(ctx)
}

// Avance lee altas_empresa.
func (a *Alta) Avance(ctx context.Context, ruc string) (*aplicacion.AvanceAlta, error) {
	filas, err := sqlc.New(a.pool).AvanceAlta(ctx, ruc)
	if err != nil || len(filas) == 0 {
		return nil, err
	}
	f := filas[0]
	av := &aplicacion.AvanceAlta{RUC: f.Ruc, Paso: f.Paso, Estado: f.Estado}
	if err := json.Unmarshal(f.Detalle, &av.Detalle); err != nil {
		return nil, fmt.Errorf("pg: detalle de altas_empresa %s: %w", ruc, err)
	}
	return av, nil
}

// EmpresaPorRUC: id o dominio.ErrNoEncontrado.
func (a *Alta) EmpresaPorRUC(ctx context.Context, ruc string) (uuid.UUID, error) {
	ids, err := sqlc.New(a.pool).EmpresaPorRUC(ctx, ruc)
	if err != nil {
		return uuid.Nil, err
	}
	if len(ids) == 0 {
		return uuid.Nil, dominio.ErrNoEncontrado
	}
	return ids[0], nil
}

// Empresa por id.
func (a *Alta) Empresa(ctx context.Context, id uuid.UUID) (dominio.Empresa, error) {
	f, err := sqlc.New(a.pool).EmpresaAlta(ctx, id)
	if err != nil {
		return dominio.Empresa{}, noEncontrado(err)
	}
	return dominio.Empresa{
		ID: f.ID, RUC: f.Ruc, RazonSocial: f.RazonSocial, NombreComercial: deTexto(f.NombreComercial),
		DireccionFiscal: f.DireccionFiscal, Ubigeo: f.Ubigeo, Telefono: deTexto(f.Telefono),
		Email: deTexto(f.Email), Estado: f.Estado, Version: int(f.Version),
		VersionTasas: int(f.VersionTasas), VersionModulos: int(f.VersionModulos),
	}, nil
}

// ExisteUbigeo consulta el catálogo INEI.
func (a *Alta) ExisteUbigeo(ctx context.Context, ubigeo string) (bool, error) {
	return sqlc.New(a.pool).ExisteDistrito(ctx, ubigeo)
}

// EnTx: transacción con tid en el contexto (tenant del outbox y de la
// auditoría; app.tenant_id también, aunque el rol no lo necesita).
func (a *Alta) EnTx(ctx context.Context, tid uuid.UUID, fn func(tx aplicacion.TxAlta) error) error {
	ctx = tenant.With(ctx, tid)
	return datos.InTenantTx(ctx, a.pool, func(tx pgx.Tx) error {
		return fn(&txAlta{txPG: &txPG{tx: tx, q: sqlc.New(tx)}})
	})
}

// txAlta: las inserciones de txPG (tenant del contexto) + las del alta.
type txAlta struct {
	*txPG
}

var _ aplicacion.TxAlta = (*txAlta)(nil)

func (t *txAlta) InsertarEmpresa(ctx context.Context, e dominio.Empresa, actor string) error {
	err := t.q.InsertarEmpresa(ctx, sqlc.InsertarEmpresaParams{
		ID: e.ID, Ruc: e.RUC, RazonSocial: e.RazonSocial, NombreComercial: aTexto(e.NombreComercial),
		DireccionFiscal: e.DireccionFiscal, Ubigeo: e.Ubigeo, Telefono: aTexto(e.Telefono), Email: aTexto(e.Email),
		Estado:  e.Estado,
		Version: int32(e.Version), VersionTasas: int32(e.VersionTasas), VersionModulos: int32(e.VersionModulos), //nolint:gosec // G115: versiones pequeñas
		Actor: pgtype.Text{String: actor, Valid: true},
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == datos.CodigoUnico && pe.ConstraintName == "empresas_ruc_key" {
		return aplicacion.ErrEmpresaExistente
	}
	return err
}

func (t *txAlta) FijarOrganizacion(ctx context.Context, empresa uuid.UUID, kcOrgID string) error {
	n, err := t.q.FijarOrganizacionEmpresa(ctx, sqlc.FijarOrganizacionEmpresaParams{
		ID: empresa, KcOrgID: pgtype.Text{String: kcOrgID, Valid: true},
	})
	return filaActualizada(n, err)
}

func (t *txAlta) GuardarAvance(ctx context.Context, av aplicacion.AvanceAlta) error {
	det, err := json.Marshal(av.Detalle)
	if err != nil {
		return fmt.Errorf("pg: detalle del alta: %w", err)
	}
	return t.q.GuardarAvanceAlta(ctx, sqlc.GuardarAvanceAltaParams{Ruc: av.RUC, Paso: av.Paso, Estado: av.Estado, Detalle: det})
}
