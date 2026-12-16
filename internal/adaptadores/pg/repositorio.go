// Package pg implementa los puertos con PostgreSQL: datos.InTenantTx (RLS) +
// sqlc (queries/) + eventos.Enqueue en la misma transacción.
package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/trace"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Repositorio implementa aplicacion.Repositorio sobre el pool del rol
// organizacion_app (RLS por tenant).
type Repositorio struct {
	pool *pgxpool.Pool
}

// NuevoRepositorio crea el repositorio.
func NuevoRepositorio(pool *pgxpool.Pool) *Repositorio { return &Repositorio{pool: pool} }

var _ aplicacion.Repositorio = (*Repositorio)(nil)

// EnTx abre una transacción del tenant del contexto (datos.InTenantTx).
func (r *Repositorio) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	return datos.InTenantTx(ctx, r.pool, func(tx pgx.Tx) error {
		return fn(&txPG{tx: tx, q: sqlc.New(tx)})
	})
}

type txPG struct {
	tx pgx.Tx
	q  *sqlc.Queries
}

var _ aplicacion.Tx = (*txPG)(nil)

func noEncontrado(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dominio.ErrNoEncontrado
	}
	return err
}

func (t *txPG) EmpresaParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Empresa, error) {
	f, err := t.q.EmpresaParaActualizar(ctx, id)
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

func (t *txPG) GuardarEmpresa(ctx context.Context, e dominio.Empresa, actor string) error {
	n, err := t.q.ActualizarEmpresa(ctx, sqlc.ActualizarEmpresaParams{
		ID: e.ID, RazonSocial: e.RazonSocial, NombreComercial: aTexto(e.NombreComercial),
		DireccionFiscal: e.DireccionFiscal, Ubigeo: e.Ubigeo, Telefono: aTexto(e.Telefono),
		Email: aTexto(e.Email), Version: int32(e.Version), //nolint:gosec // G115: versión pequeña
		ActualizadoPor: pgtype.Text{String: actor, Valid: true},
	})
	return filaActualizada(n, err)
}

func (t *txPG) ExisteUbigeo(ctx context.Context, ubigeo string) (bool, error) {
	return t.q.ExisteDistrito(ctx, ubigeo)
}

func (t *txPG) EstablecimientoParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Establecimiento, error) {
	f, err := t.q.EstablecimientoParaActualizar(ctx, id)
	if err != nil {
		return dominio.Establecimiento{}, noEncontrado(err)
	}
	return establecimiento(sqlc.EstablecimientoDomicilioFiscalRow(f)), nil
}

func (t *txPG) DomicilioFiscal(ctx context.Context) (*dominio.Establecimiento, error) {
	filas, err := t.q.EstablecimientoDomicilioFiscal(ctx)
	if err != nil || len(filas) == 0 {
		return nil, err
	}
	e := establecimiento(filas[0])
	return &e, nil
}

func establecimiento(f sqlc.EstablecimientoDomicilioFiscalRow) dominio.Establecimiento {
	return dominio.Establecimiento{
		ID: f.ID, Nombre: f.Nombre, Codigo: f.Codigo, CodigoSunat: f.CodigoSunat,
		EsPuntoVenta: f.EsPuntoVenta, EsAlmacen: f.EsAlmacen, Direccion: f.Direccion, Ubigeo: f.Ubigeo,
		HeredaDomicilioFiscal: f.HeredaDomicilioFiscal, Activo: f.Activo, Version: int(f.Version),
	}
}

func (t *txPG) Duplicados(ctx context.Context, d dominio.DatosEstablecimiento, excluir uuid.UUID) (aplicacion.Duplicados, error) {
	f, err := t.q.EstablecimientosDuplicados(ctx, sqlc.EstablecimientosDuplicadosParams{
		Nombre: d.Nombre, Codigo: d.Codigo, CodigoSunat: d.CodigoSunat, Excluir: excluir,
	})
	if err != nil {
		return aplicacion.Duplicados{}, err
	}
	return aplicacion.Duplicados{Nombre: f.Nombre, Codigo: f.Codigo, CodigoSunat: f.CodigoSunat}, nil
}

func (t *txPG) PuntosVentaActivos(ctx context.Context) (int, error) {
	n, err := t.q.ContarPuntosVentaActivos(ctx)
	return int(n), err
}

func (t *txPG) InsertarEstablecimiento(ctx context.Context, e dominio.Establecimiento, actor string) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	err := t.q.InsertarEstablecimiento(ctx, sqlc.InsertarEstablecimientoParams{
		ID: e.ID, TenantID: tid, Nombre: e.Nombre, Codigo: e.Codigo, CodigoSunat: e.CodigoSunat,
		EsPuntoVenta: e.EsPuntoVenta, EsAlmacen: e.EsAlmacen, Direccion: e.Direccion, Ubigeo: e.Ubigeo,
		HeredaDomicilioFiscal: e.HeredaDomicilioFiscal, Activo: e.Activo,
		Version: int32(e.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	})
	return unicidad(err)
}

func (t *txPG) GuardarEstablecimiento(ctx context.Context, e dominio.Establecimiento, actor string) error {
	n, err := t.q.ActualizarEstablecimiento(ctx, sqlc.ActualizarEstablecimientoParams{
		ID: e.ID, Nombre: e.Nombre, Codigo: e.Codigo, CodigoSunat: e.CodigoSunat,
		EsPuntoVenta: e.EsPuntoVenta, EsAlmacen: e.EsAlmacen, Direccion: e.Direccion, Ubigeo: e.Ubigeo,
		HeredaDomicilioFiscal: e.HeredaDomicilioFiscal, Activo: e.Activo,
		Version: int32(e.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	})
	return filaActualizada(n, unicidad(err))
}

// indicesUnicos: índice único de establecimientos → campo del contrato. Es
// la segunda barrera de L3 (la primera es Duplicados, bajo el bloqueo de la
// empresa).
var indicesUnicos = map[string]struct{ campo, msg string }{
	"establecimientos_nombre":                     {"nombre", aplicacion.MsgNombreDuplicado},
	"establecimientos_codigo":                     {"codigo", aplicacion.MsgCodigoDuplicado},
	"establecimientos_tenant_id_codigo_sunat_key": {"codigoSunat", aplicacion.MsgCodigoSunatDuplicado},
}

func unicidad(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == datos.CodigoUnico {
		if c, ok := indicesUnicos[pe.ConstraintName]; ok {
			return dominio.Validacion(c.campo, c.msg)
		}
	}
	return err
}

func filaActualizada(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return dominio.ErrNoEncontrado
	}
	return nil
}

func (t *txPG) Auditar(ctx context.Context, a aplicacion.Auditoria) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("pg: id de auditoría: %w", err)
	}
	antes, err := jsonONulo(a.Antes)
	if err != nil {
		return err
	}
	despues, err := jsonONulo(a.Despues)
	if err != nil {
		return err
	}
	var traza pgtype.Text
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traza = pgtype.Text{String: sc.TraceID().String(), Valid: true}
	}
	return t.q.InsertarAuditoria(ctx, sqlc.InsertarAuditoriaParams{
		ID: id, TenantID: tid, Actor: a.Actor, Accion: a.Accion, Entidad: a.Entidad,
		EntidadID: a.EntidadID, Antes: antes, Despues: despues, TraceID: traza,
	})
}

func (t *txPG) Publicar(ctx context.Context, e aplicacion.Evento) error {
	ev, err := eventos.Nuevo(e.Tipo, e.Agregado, int64(e.Version), e.Data)
	if err != nil {
		return err
	}
	return eventos.Enqueue(ctx, t.tx, ev)
}

func jsonONulo(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("pg: serializar auditoría: %w", err)
	}
	return b, nil
}

func deTexto(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func aTexto(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}
