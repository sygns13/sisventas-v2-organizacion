//go:build e2e

package e2e_test

// orgctl snapshots solicitar (03-organizacion T11, R255) dentro del contenedor
// del servicio con la sesión platform-admin por device grant: encola un
// OrganizacionSnapshot de la empresa B y el relay lo publica. Un tenant
// inexistente sale con 3. Requiere la imagen del servicio al día (`task up`).

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

func TestE2E_OrgctlSnapshots(t *testing.T) {
	dom := env(t, "SV_DOMINIO", "sisventas.localhost")
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dom+"/realms/sisventas", c)
	asegurarEmpresaB(t)
	passP := idp.Preparar(t, kc.Plataforma)
	var secreto string

	// enB consulta el outbox de B con el rol _owner (RLS forzada: por tenant).
	owner := conectar(t, "owner")
	enB := func(sql string, dest ...any) {
		t.Helper()
		tx, err := owner.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(t.Context(), "SELECT set_config('app.tenant_id', $1, true)", kc.TenantB.String()); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(t.Context(), sql, kc.TenantB).Scan(dest...); err != nil {
			t.Fatal(err)
		}
	}
	const snap = `FROM outbox WHERE tenant_id = $1::uuid AND tipo LIKE '%.OrganizacionSnapshot.v1'`
	var antes int
	enB("SELECT count(*) "+snap, &antes)

	code, out := orgctlServicio(t, idp.AprobarDispositivo(t, kc.Plataforma, passP, &secreto),
		"snapshots", "solicitar", "-tenant", kc.TenantB.String())
	if code != 0 || !strings.Contains(out, "snapshots encolados: 1") {
		t.Fatalf("snapshots: código %d\n%s", code, out)
	}
	// Un evento más en el outbox de B y el relay lo publica (publicado_en).
	var total, pendientes int
	for range 40 {
		enB("SELECT count(*), count(*) FILTER (WHERE publicado_en IS NULL) "+snap, &total, &pendientes)
		if total == antes+1 && pendientes == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if total != antes+1 || pendientes != 0 {
		t.Fatalf("OrganizacionSnapshot de B: %d nuevos (quiero 1), %d sin publicar", total-antes, pendientes)
	}

	// Tenant inexistente: 3 sin encolar nada.
	kc.EsperarOtroTOTP() // KC no acepta el mismo código dos veces
	if code, out := orgctlServicio(t, idp.AprobarDispositivo(t, kc.Plataforma, passP, &secreto),
		"snapshots", "solicitar", "-tenant", uuid.NewString()); code != 3 {
		t.Fatalf("tenant inexistente: código %d\n%s", code, out)
	}
}
