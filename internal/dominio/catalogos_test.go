package dominio_test

import (
	"testing"
	"time"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func TestRolesConTexto(t *testing.T) {
	owner := dominio.RolesConTexto([]string{dominio.RolOwner})
	if len(owner) != len(dominio.RolesEmpresa) {
		t.Fatalf("owner: %d roles", len(owner))
	}
	for i, r := range owner {
		if r.Codigo != dominio.RolesEmpresa[i] || r.Nombre == "" || r.Descripcion == "" {
			t.Errorf("rol %d sin texto u orden distinto: %+v", i, r)
		}
	}
	if rs := dominio.RolesConTexto([]string{dominio.RolAdmin}); len(rs) != 5 || rs[0].Codigo == dominio.RolOwner {
		t.Fatalf("admin no asigna owner (IDN-R4): %+v", rs)
	}
	if rs := dominio.RolesConTexto([]string{dominio.RolCajero}); len(rs) != 0 {
		t.Fatalf("cajero: %+v", rs)
	}
}

func TestTasaVigenteEn(t *testing.T) {
	hasta := dominio.Fecha(2025, 12, 31)
	tasa := dominio.TasaImpuesto{VigenteDesde: dominio.Fecha(2020, 1, 1), VigenteHasta: &hasta}
	for d, want := range map[time.Time]bool{
		dominio.Fecha(2019, 12, 31): false, dominio.Fecha(2020, 1, 1): true,
		dominio.Fecha(2025, 12, 31): true, dominio.Fecha(2026, 1, 1): false,
	} {
		if got := tasa.VigenteEn(d); got != want {
			t.Errorf("%s: %v", d.Format(time.DateOnly), got)
		}
	}
	abierta := dominio.TasaImpuesto{VigenteDesde: dominio.Fecha(2026, 1, 1)}
	if !abierta.VigenteEn(dominio.Fecha(2099, 1, 1)) {
		t.Error("vigencia abierta")
	}
}

func TestHoraLima(t *testing.T) {
	h := dominio.HoraLima(time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC))
	if h.Hour() != 23 || h.Day() != 31 {
		t.Fatalf("hora Lima: %v", h)
	}
}
