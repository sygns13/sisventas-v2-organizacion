package aplicacion_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/lecturasmem"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

var (
	tenantC = uuid.MustParse("0193a1c0-0000-7000-8000-0000000000c1")
	tenantD = uuid.MustParse("0193a1c0-0000-7000-8000-0000000000d1")
)

func consultas(t *testing.T) (*aplicacion.Consultas, *lecturasmem.Memoria) {
	t.Helper()
	m := lecturasmem.Nueva(nil, nil)
	hasta := dominio.Fecha(2025, 12, 31)
	m.Sembrar(lecturasmem.Tenant{
		Empresa: dominio.Empresa{ID: tenantC, RUC: "20100000001"},
		Establecimientos: []dominio.Establecimiento{
			{ID: uuid.New(), Nombre: "Principal", Activo: true},
			{ID: uuid.New(), Nombre: "Cerrado", Activo: false},
		},
		Tasas: []dominio.TasaImpuesto{
			{ID: uuid.New(), Nombre: "IGV 18 %", VigenteDesde: dominio.Fecha(2020, 1, 1), VigenteHasta: &hasta},
			{ID: uuid.New(), Nombre: "IGV 16 %", VigenteDesde: dominio.Fecha(2026, 1, 1)},
		},
	})
	usuarios := make([]dominio.UsuarioEmpresa, 0, 25)
	for i := range 25 {
		usuarios = append(usuarios, dominio.UsuarioEmpresa{
			ID: fmt.Sprintf("u%02d", i), Nombres: "Ana", Apellidos: fmt.Sprintf("Pérez %02d", i),
			Email: fmt.Sprintf("ana%02d@d.pe", i), Estado: dominio.EstadoActivo,
		})
	}
	usuarios[3].Email = "100%_real@d.pe"
	m.Sembrar(lecturasmem.Tenant{Empresa: dominio.Empresa{ID: tenantD}, Usuarios: usuarios})
	return aplicacion.NuevasConsultas(m), m
}

func enTenant(t *testing.T, id uuid.UUID) context.Context { return tenant.With(t.Context(), id) }

func TestConsultas_EmpresaActual(t *testing.T) {
	c, _ := consultas(t)
	e, err := c.EmpresaActual(enTenant(t, tenantC))
	if err != nil || e.RUC != "20100000001" {
		t.Fatalf("empresa: %+v, %v", e, err)
	}
	if _, err := c.EmpresaActual(t.Context()); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatalf("sin tenant: %v", err)
	}
	if _, err := c.EmpresaActual(enTenant(t, uuid.New())); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("tenant sin empresa: %v", err)
	}
}

func TestConsultas_Establecimientos(t *testing.T) {
	c, _ := consultas(t)
	ctx := enTenant(t, tenantC)
	todos, _ := c.Establecimientos(ctx, nil)
	si, no := true, false
	activos, _ := c.Establecimientos(ctx, &si)
	inactivos, _ := c.Establecimientos(ctx, &no)
	if len(todos) != 2 || len(activos) != 1 || len(inactivos) != 1 || inactivos[0].Nombre != "Cerrado" {
		t.Fatalf("todos %d, activos %d, inactivos %v", len(todos), len(activos), inactivos)
	}
	mis, err := c.MisEstablecimientos(ctx, "")
	if err != nil || len(mis) != 0 {
		t.Fatalf("sin usuario: %v, %v", mis, err)
	}
}

func TestConsultas_TasasVigentesEn(t *testing.T) {
	c, _ := consultas(t)
	ctx := enTenant(t, tenantC)
	for fecha, want := range map[string]string{"2025-12-31": "IGV 18 %", "2026-01-01": "IGV 16 %", "2030-06-01": "IGV 16 %"} {
		ts, err := c.TasasImpuesto(ctx, &fecha)
		if err != nil || len(ts) != 1 || ts[0].Nombre != want {
			t.Errorf("%s: %v, %v", fecha, ts, err)
		}
	}
	antes := "2019-12-31"
	if ts, _ := c.TasasImpuesto(ctx, &antes); len(ts) != 0 {
		t.Errorf("antes de toda vigencia: %v", ts)
	}
	if ts, _ := c.TasasImpuesto(ctx, nil); len(ts) != 2 {
		t.Errorf("sin fecha: %v", ts)
	}
	mala := "31/12/2025"
	var val *dominio.ErrValidacion
	if _, err := c.TasasImpuesto(ctx, &mala); !errors.As(err, &val) || val.Campos["vigentesEn"] == nil {
		t.Fatalf("fecha inválida: %v", err)
	}
}

func TestConsultas_UsuariosPaginacion(t *testing.T) {
	c, _ := consultas(t)
	ctx := enTenant(t, tenantD)
	p, err := c.UsuariosEmpresa(ctx, nil, 2, 10)
	if err != nil || p.Total != 25 || len(p.Items) != 5 || p.Items[0].ID != "u20" || p.Pagina != 2 || p.Tamano != 10 {
		t.Fatalf("página 2: %+v, %v", p, err)
	}
	if p, _ := c.UsuariosEmpresa(ctx, nil, 9, 10); len(p.Items) != 0 || p.Total != 25 {
		t.Fatalf("más allá del final: %+v", p)
	}
	buscar := "  pérez 07 "
	if p, _ := c.UsuariosEmpresa(ctx, &buscar, 0, 20); p.Total != 1 || p.Items[0].ID != "u07" {
		t.Fatalf("buscar: %+v", p)
	}
	// % y _ se buscan literales (escapados).
	literal := "100%_"
	if p, _ := c.UsuariosEmpresa(ctx, &literal, 0, 20); p.Total != 1 || p.Items[0].ID != "u03" {
		t.Fatalf("comodines literales: %+v", p)
	}
	// Otro tenant: nada de D.
	if p, _ := c.UsuariosEmpresa(enTenant(t, tenantC), nil, 0, 20); p.Total != 0 {
		t.Fatalf("aislamiento: %+v", p)
	}
}

func TestConsultas_UsuariosValidacion(t *testing.T) {
	c, _ := consultas(t)
	largo := string(make([]rune, 101))
	for _, caso := range []struct {
		buscar         *string
		pagina, tamano int
		campo          string
	}{
		{nil, -1, 20, "pagina"}, {nil, 0, 0, "tamano"}, {nil, 0, 101, "tamano"}, {&largo, 0, 20, "buscar"},
	} {
		_, err := c.UsuariosEmpresa(enTenant(t, tenantD), caso.buscar, caso.pagina, caso.tamano)
		var val *dominio.ErrValidacion
		if !errors.As(err, &val) || val.Campos[caso.campo] == nil {
			t.Errorf("%s: %v", caso.campo, err)
		}
	}
}

func TestConsultas_UsuarioYRoles(t *testing.T) {
	c, _ := consultas(t)
	ctx := enTenant(t, tenantD)
	if u, err := c.UsuarioEmpresa(ctx, "u05"); err != nil || u == nil || u.ID != "u05" {
		t.Fatalf("u05: %v, %v", u, err)
	}
	if u, err := c.UsuarioEmpresa(enTenant(t, tenantC), "u05"); err != nil || u != nil {
		t.Fatalf("u05 desde otro tenant: %v, %v", u, err)
	}
	if rs := c.RolesAsignables([]string{dominio.RolAdmin}); len(rs) != 5 || rs[0].Codigo != dominio.RolAdmin || rs[0].Nombre == "" {
		t.Fatalf("roles de admin: %+v", rs)
	}
	if rs := c.RolesAsignables([]string{dominio.RolVendedor}); len(rs) != 0 {
		t.Fatalf("roles de vendedor: %+v", rs)
	}
}

func TestConsultas_HoraServidorLima(t *testing.T) {
	c, _ := consultas(t)
	c.ConRelojConsultas(func() time.Time { return time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC) })
	h := c.HoraServidor()
	if _, off := h.Zone(); off != -5*3600 || h.Day() != 18 || h.Hour() != 22 {
		t.Fatalf("hora Lima: %v", h)
	}
}

func TestConsultas_Delegadas(t *testing.T) {
	c, m := consultas(t)
	ctx := enTenant(t, tenantC)
	if _, err := c.Modulos(ctx); err != nil {
		t.Fatal(err)
	}
	if p, err := c.Preferencias(ctx); err != nil || p.Version != 1 {
		t.Fatalf("preferencias predeterminadas: %+v, %v", p, err)
	}
	for _, fn := range []func() error{
		func() error { _, err := c.Departamentos(ctx); return err },
		func() error { _, err := c.Provincias(ctx, "02"); return err },
		func() error { _, err := c.Distritos(ctx, "0201"); return err },
		func() error { _, err := c.TiposDocumentoIdentidad(ctx); return err },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	m.Fallar = errors.New("bd caída")
	if _, err := c.TasasImpuesto(ctx, nil); err == nil {
		t.Fatal("se esperaba el error del puerto")
	}
	if _, err := c.UsuariosEmpresa(ctx, nil, 0, 20); err == nil {
		t.Fatal("se esperaba el error del puerto")
	}
	if c.Lecturas() != aplicacion.Lecturas(m) {
		t.Fatal("Lecturas debe exponer el puerto")
	}
}

func TestPatronILIKE(t *testing.T) {
	for in, want := range map[string]string{"": "%%", "ana": "%ana%", `a%b_c\d`: `%a\%b\_c\\d%`} {
		if got := aplicacion.PatronILIKE(in); got != want {
			t.Errorf("%q: %q, se esperaba %q", in, got, want)
		}
	}
}
