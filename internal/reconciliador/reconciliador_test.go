package reconciliador_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"
)

type casos struct {
	n   atomic.Int32
	err error
}

func (c *casos) Reconciliar(_ context.Context, tenants []uuid.UUID) (aplicacion.Reporte, error) {
	c.n.Add(1)
	return aplicacion.Reporte{Tenants: max(1, len(tenants)), Usuarios: 1, Corregidos: map[string]int{dominio.CampoRoles: 1},
		SinResolver: []aplicacion.Diferencia{{Tenant: uuid.New(), Tipo: aplicacion.MiembroSinPerfil}}}, c.err
}

func TestCiclo(t *testing.T) {
	c := &casos{}
	r, err := reconciliador.Nuevo(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, ok, err := r.Ciclo(t.Context(), nil)
	if err != nil || !ok || rep.Usuarios != 1 || c.n.Load() != 1 {
		t.Fatalf("%v %v %+v", ok, err, rep)
	}
	c.err = errors.New("BD caída")
	if _, _, err := r.Ciclo(t.Context(), nil); !errors.Is(err, c.err) {
		t.Fatalf("err = %v", err)
	}
}

func TestCiclo_OtraReplicaTieneElBloqueo(t *testing.T) {
	c := &casos{}
	ocupado := func(context.Context, func(context.Context) error) (bool, error) { return false, nil }
	r, _ := reconciliador.Nuevo(c, ocupado)
	if _, ok, err := r.Ciclo(t.Context(), nil); ok || err != nil || c.n.Load() != 0 {
		t.Fatalf("ok = %v, err = %v, ciclos %d", ok, err, c.n.Load())
	}
}

func TestEjecutar(t *testing.T) {
	c := &casos{}
	r, _ := reconciliador.Nuevo(c, nil)
	if err := r.Ejecutar(t.Context(), 0); err == nil {
		t.Fatal("intervalo 0 → error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	hecho := make(chan error)
	go func() { hecho <- r.Ejecutar(ctx, 10*time.Millisecond) }()
	for c.n.Load() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-hecho; err != nil {
		t.Fatal(err)
	}
}
