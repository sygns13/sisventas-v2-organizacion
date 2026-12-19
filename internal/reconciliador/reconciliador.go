// Package reconciliador ejecuta la reconciliación de usuarios con el IdP
// (design §6.4; aplicacion.Servicio.Reconciliar): un ciclo cada
// SV_RECONCILIAR_CADA en el servicio y uno a pedido en orgctl usuarios
// reconciliar. Registra el reporte en el log (sin emails ni documentos) y en
// las métricas organizacion_reconciliacion_diferencias y
// organizacion_reconciliacion_duracion.
package reconciliador

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

const instrumentacion = "github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"

// Resultados de la métrica de diferencias.
const (
	Corregida   = "corregida"
	SinResolver = "sin_resolver"
)

// Casos: el caso de uso (aplicacion.Servicio).
type Casos interface {
	Reconciliar(ctx context.Context, tenants []uuid.UUID) (aplicacion.Reporte, error)
}

// Bloqueo ejecuta fn solo si obtiene el bloqueo exclusivo del ciclo (una
// sola réplica del servicio reconcilia a la vez); ok = false si otra lo
// tiene (pg.BloqueoReconciliador).
type Bloqueo func(ctx context.Context, fn func(ctx context.Context) error) (ok bool, err error)

// Reconciliador: ciclo con bloqueo, log y métricas.
type Reconciliador struct {
	casos       Casos
	bloqueo     Bloqueo
	diferencias metric.Int64Counter
	duracion    metric.Float64Histogram
}

// Nuevo crea el reconciliador. bloqueo nil = sin bloqueo (orgctl con
// --tenant, pruebas).
func Nuevo(casos Casos, bloqueo Bloqueo) (*Reconciliador, error) {
	m := otel.Meter(instrumentacion)
	dif, err := m.Int64Counter("organizacion_reconciliacion_diferencias",
		metric.WithDescription("Diferencias entre el IdP y usuarios_empresa, por tipo y resultado (corregida o sin_resolver)"))
	if err != nil {
		return nil, err
	}
	dur, err := m.Float64Histogram("organizacion_reconciliacion_duracion", metric.WithUnit("s"),
		metric.WithDescription("Duración de un ciclo de reconciliación con el IdP"))
	if err != nil {
		return nil, err
	}
	if bloqueo == nil {
		bloqueo = func(ctx context.Context, fn func(ctx context.Context) error) (bool, error) { return true, fn(ctx) }
	}
	return &Reconciliador{casos: casos, bloqueo: bloqueo, diferencias: dif, duracion: dur}, nil
}

// Ciclo reconcilia tenants (vacío = todos) si obtiene el bloqueo. ok =
// false: otra réplica estaba reconciliando (no es un error).
func (r *Reconciliador) Ciclo(ctx context.Context, tenants []uuid.UUID) (rep aplicacion.Reporte, ok bool, err error) {
	ok, err = r.bloqueo(ctx, func(ctx context.Context) error {
		inicio := time.Now()
		rep, err = r.casos.Reconciliar(ctx, tenants)
		r.registrar(ctx, rep, time.Since(inicio), err)
		return err
	})
	return rep, ok, err
}

func (r *Reconciliador) registrar(ctx context.Context, rep aplicacion.Reporte, d time.Duration, err error) {
	ctx = context.WithoutCancel(ctx)
	resultado := "ok"
	if err != nil {
		resultado = "error"
	}
	r.duracion.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("resultado", resultado)))
	for campo, n := range rep.Corregidos {
		r.diferencias.Add(ctx, int64(n), metric.WithAttributes(attribute.String("tipo", campo), attribute.String("resultado", Corregida)))
	}
	for _, dif := range rep.SinResolver {
		r.diferencias.Add(ctx, 1, metric.WithAttributes(attribute.String("tipo", dif.Tipo), attribute.String("resultado", SinResolver)))
		slog.WarnContext(ctx, "diferencia con el IdP sin resolver", slog.String("tenant_id", dif.Tenant.String()),
			slog.String("usuario_id", dif.Usuario), slog.String("tipo", dif.Tipo), slog.String("detalle", dif.Detalle))
	}
	attrs := []any{slog.Int("tenants", rep.Tenants), slog.Int("usuarios_corregidos", rep.Usuarios),
		slog.Int("sin_resolver", len(rep.SinResolver)), slog.Float64("duracion_s", d.Seconds())}
	if err != nil {
		slog.ErrorContext(ctx, "reconciliación con el IdP fallida", append(attrs, slog.Any("error", err))...)
		return
	}
	slog.InfoContext(ctx, "reconciliación con el IdP", attrs...)
}

// Ejecutar corre un ciclo cada intervalo (el primero tras un intervalo:
// no compite con el arranque) hasta que ctx termina. Un ciclo fallido solo
// se registra.
func (r *Reconciliador) Ejecutar(ctx context.Context, cada time.Duration) error {
	if cada <= 0 {
		return errors.New("reconciliador: intervalo no positivo")
	}
	t := time.NewTicker(cada)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, ok, err := r.Ciclo(ctx, nil); err == nil && !ok {
				slog.DebugContext(ctx, "reconciliación omitida: otra réplica tiene el bloqueo")
			}
		}
	}
}
