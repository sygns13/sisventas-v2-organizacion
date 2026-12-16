package pg

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// codigoExclusion: exclusion_violation (restricciones EXCLUDE de tasas_impuesto).
const codigoExclusion = "23P01"

// restriccionesTasas: EXCLUDE de tasas_impuesto (segunda barrera de las
// vigencias, 00001) → error de dominio.
var restriccionesTasas = map[string]error{
	"tasas_vigencia_sin_solape": dominio.ErrSolapeVigencia,
	"tasas_una_predeterminada":  dominio.ErrPredeterminadaDuplicada,
}

func exclusion(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == codigoExclusion {
		if e, ok := restriccionesTasas[pe.ConstraintName]; ok {
			return e
		}
	}
	return err
}

func (t *txPG) Tasas(ctx context.Context) ([]dominio.TasaImpuesto, error) {
	filas, err := t.q.Tasas(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.TasaImpuesto, 0, len(filas))
	for _, f := range filas {
		tasa, err := tasaDeFila(f)
		if err != nil {
			return nil, err
		}
		out = append(out, tasa)
	}
	return out, nil
}

func (t *txPG) TasaParaActualizar(ctx context.Context, id uuid.UUID) (dominio.TasaImpuesto, error) {
	f, err := t.q.TasaParaActualizar(ctx, id)
	if err != nil {
		return dominio.TasaImpuesto{}, noEncontrado(err)
	}
	return tasaDeFila(sqlc.TasasRow(f))
}

func tasaDeFila(f sqlc.TasasRow) (dominio.TasaImpuesto, error) {
	p, err := centesimas(f.Porcentaje)
	if err != nil {
		return dominio.TasaImpuesto{}, err
	}
	return dominio.TasaImpuesto{
		ID: f.ID, CodigoTributo: f.CodigoTributo, Nombre: f.Nombre, Porcentaje: p,
		VigenteDesde: f.VigenteDesde.Time, VigenteHasta: deFecha(f.VigenteHasta),
		Predeterminada: f.Predeterminada, Version: int(f.Version),
	}, nil
}

func (t *txPG) InsertarTasa(ctx context.Context, tasa dominio.TasaImpuesto, actor string) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	err := t.q.InsertarTasa(ctx, sqlc.InsertarTasaParams{
		ID: tasa.ID, TenantID: tid, CodigoTributo: tasa.CodigoTributo, Nombre: tasa.Nombre,
		Porcentaje: numerico(tasa.Porcentaje), VigenteDesde: aFecha(&tasa.VigenteDesde),
		VigenteHasta: aFecha(tasa.VigenteHasta), Predeterminada: tasa.Predeterminada,
		Version: int32(tasa.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	})
	return exclusion(err)
}

func (t *txPG) GuardarTasa(ctx context.Context, tasa dominio.TasaImpuesto) error {
	n, err := t.q.ActualizarTasa(ctx, sqlc.ActualizarTasaParams{
		ID: tasa.ID, CodigoTributo: tasa.CodigoTributo, Nombre: tasa.Nombre,
		Porcentaje: numerico(tasa.Porcentaje), VigenteDesde: aFecha(&tasa.VigenteDesde),
		VigenteHasta: aFecha(tasa.VigenteHasta), Predeterminada: tasa.Predeterminada,
		Version: int32(tasa.Version), //nolint:gosec // G115: versión pequeña
	})
	return filaActualizada(n, exclusion(err))
}

func (t *txPG) FijarVersionTasas(ctx context.Context, empresa uuid.UUID, version int) error {
	n, err := t.q.FijarVersionTasas(ctx, sqlc.FijarVersionTasasParams{
		ID: empresa, Version: int32(version), //nolint:gosec // G115: versión pequeña
	})
	return filaActualizada(n, err)
}

func (t *txPG) Modulos(ctx context.Context) (dominio.EstadoModulos, error) {
	filas, err := t.q.Modulos(ctx)
	if err != nil {
		return dominio.EstadoModulos{}, err
	}
	m := make(map[string]bool, len(filas))
	for _, f := range filas {
		m[f.Modulo] = f.Habilitado
	}
	return dominio.EstadoDeMapa(m), nil
}

func (t *txPG) GuardarModulos(ctx context.Context, e dominio.EstadoModulos, actor string) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	for modulo, habilitado := range e.Mapa() {
		if err := t.q.GuardarModulo(ctx, sqlc.GuardarModuloParams{
			TenantID: tid, Modulo: modulo, Habilitado: habilitado, Actor: pgtype.Text{String: actor, Valid: true},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (t *txPG) FijarVersionModulos(ctx context.Context, empresa uuid.UUID, version int) error {
	n, err := t.q.FijarVersionModulos(ctx, sqlc.FijarVersionModulosParams{
		ID: empresa, Version: int32(version), //nolint:gosec // G115: versión pequeña
	})
	return filaActualizada(n, err)
}

func (t *txPG) Preferencias(ctx context.Context) (dominio.Preferencias, error) {
	filas, err := t.q.Preferencias(ctx)
	if err != nil || len(filas) == 0 {
		return dominio.PreferenciasPredeterminadas(), err
	}
	f := filas[0]
	return dominio.Preferencias{DatosPreferencias: dominio.DatosPreferencias{
		ImpresionCopias: int(f.ImpresionCopias), ImpresionVistaPrevia: f.ImpresionVistaPrevia,
		ImpresionFormato: f.ImpresionFormato, MfaObligatorioAdmins: f.MfaObligatorioAdmins,
		MonedaPredeterminada: f.MonedaPredeterminada,
	}, Version: int(f.Version)}, nil
}

func (t *txPG) GuardarPreferencias(ctx context.Context, p dominio.Preferencias, actor string) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return t.q.GuardarPreferencias(ctx, sqlc.GuardarPreferenciasParams{
		TenantID: tid, ImpresionCopias: int16(p.ImpresionCopias), //nolint:gosec // G115: 0 a 5 (validado)
		ImpresionVistaPrevia: p.ImpresionVistaPrevia, ImpresionFormato: p.ImpresionFormato,
		MfaObligatorioAdmins: p.MfaObligatorioAdmins, MonedaPredeterminada: p.MonedaPredeterminada,
		Version: int32(p.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	})
}

func (t *txPG) AdministradoresEmpresa(ctx context.Context) ([]string, error) {
	return t.q.AdministradoresEmpresa(ctx)
}

func (t *txPG) MfaRequerido(ctx context.Context, usuario string) (bool, error) {
	return t.q.MfaRequerido(ctx, usuario)
}

// numerico: centésimas → numeric(5,2).
func numerico(p dominio.Porcentaje) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(int64(p)), Exp: -2, Valid: true}
}

// centesimas: numeric → centésimas (cualquier exponente; la columna tiene 2
// decimales).
func centesimas(n pgtype.Numeric) (dominio.Porcentaje, error) {
	if !n.Valid || n.NaN || n.InfinityModifier != pgtype.Finite || n.Int == nil {
		return 0, fmt.Errorf("pg: porcentaje inválido: %+v", n)
	}
	v := new(big.Int).Set(n.Int)
	diez := big.NewInt(10)
	for e := n.Exp + 2; e > 0; e-- {
		v.Mul(v, diez)
	}
	for e := n.Exp + 2; e < 0; e++ {
		var resto big.Int
		v.QuoRem(v, diez, &resto)
		if resto.Sign() != 0 {
			return 0, fmt.Errorf("pg: porcentaje con más de 2 decimales: %+v", n)
		}
	}
	if !v.IsInt64() {
		return 0, fmt.Errorf("pg: porcentaje fuera de rango: %+v", n)
	}
	return dominio.Porcentaje(v.Int64()), nil
}

func aFecha(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: *t, Valid: true}
}

func deFecha(d pgtype.Date) *time.Time {
	if !d.Valid {
		return nil
	}
	t := d.Time
	return &t
}
