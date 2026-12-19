package integracion_test

import (
	"context"
	"testing"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
)

// Una sola réplica reconcilia a la vez (advisory lock de sesión, T7); al
// terminar el ciclo el bloqueo queda libre.
func TestReconciliador_Bloqueo(t *testing.T) {
	a := nuevaAPI(t)
	r1 := pg.NuevoRepositorio(a.app)
	r2 := pg.NuevoRepositorio(testkit.Pool(t, a.bd.App)) // otra réplica: otro pool
	dentro := false
	ok, err := r1.ConBloqueo(t.Context(), func(ctx context.Context) error {
		dentro = true
		ok2, err := r2.ConBloqueo(ctx, func(context.Context) error {
			t.Error("la segunda réplica no debe reconciliar mientras la primera tiene el bloqueo")
			return nil
		})
		if ok2 || err != nil {
			t.Errorf("segunda réplica: ok=%v err=%v", ok2, err)
		}
		return nil
	})
	if !ok || err != nil || !dentro {
		t.Fatalf("primera réplica: ok=%v err=%v", ok, err)
	}
	if ok, err := r2.ConBloqueo(t.Context(), func(context.Context) error { return nil }); !ok || err != nil {
		t.Fatalf("liberado: ok=%v err=%v", ok, err)
	}
}
