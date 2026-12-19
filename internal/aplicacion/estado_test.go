package aplicacion_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// --- Doble: lecturas del estado completo y de la reconciliación (T7) ---

func (m *memoria) Tenants(context.Context) ([]uuid.UUID, error) { return []uuid.UUID{m.tid}, nil }

func (m *memoria) Establecimientos(context.Context) ([]dominio.Establecimiento, error) {
	out := slices.Collect(maps.Values(m.ests))
	slices.SortFunc(out, func(a, b dominio.Establecimiento) int { return strings.Compare(a.CodigoSunat, b.CodigoSunat) })
	return out, nil
}

func (m *memoria) UsuariosEmpresa(context.Context) ([]dominio.UsuarioEmpresa, error) {
	var out []dominio.UsuarioEmpresa
	for _, id := range slices.Sorted(maps.Keys(m.usuarios)) {
		if u := m.usuarios[id]; u.Visible() {
			out = append(out, u)
		}
	}
	return out, nil
}

func (m *memoria) UsuariosConciliables(context.Context) ([]aplicacion.UsuarioConciliable, error) {
	var out []aplicacion.UsuarioConciliable
	for _, id := range slices.Sorted(maps.Keys(m.usuarios)) {
		if u := m.usuarios[id]; u.Estado != dominio.EstadoFallido {
			out = append(out, aplicacion.UsuarioConciliable{ID: u.ID, Email: u.Email, Estado: u.Estado,
				Roles: u.Roles, Version: u.Version, ActualizadoEn: reloj()})
		}
	}
	return out, nil
}

// multi reparte las transacciones entre los dobles de varios tenants (por
// el tenant del contexto).
type multi map[uuid.UUID]*memoria

func (mm multi) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	id, _ := tenant.From(ctx)
	m, ok := mm[id]
	if !ok {
		return dominio.ErrNoEncontrado
	}
	return m.EnTx(ctx, fn)
}

func (mm multi) Tenants(context.Context) ([]uuid.UUID, error) {
	return slices.SortedFunc(maps.Keys(mm), func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) }), nil
}

// --- ObtenerEstadoTenant ---

func TestObtenerEstadoTenant(t *testing.T) {
	e := nuevoEscenario(t)
	e.m.tasas[uuid.New()] = dominio.TasaImpuesto{ID: uuid.New(), CodigoTributo: "IGV", Nombre: "IGV 18 %",
		Porcentaje: 1800, VigenteDesde: reloj(), Predeterminada: true, Version: 1}
	e.m.modulos = dominio.EstadoModulos{Inventario: true, Caja: true}
	e.m.empresa.VersionModulos = 4
	activo := e.sembrarUsuario("ana@empresa.pe", dominio.EstadoActivo, dominio.RolVendedor)
	e.m.usuarios["op-1"] = dominio.UsuarioEmpresa{ID: "op-1", Email: "p@empresa.pe", Estado: dominio.EstadoPendienteIdP}
	e.m.usuarios["op-2"] = dominio.UsuarioEmpresa{ID: "op-2", Email: "f@empresa.pe", Estado: dominio.EstadoFallido}

	est, err := e.s.ObtenerEstadoTenant(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if est.Empresa.ID != e.tid || len(est.Establecimientos) != 1 || len(est.Tasas) != 1 ||
		!est.Modulos.Inventario || est.Modulos.Version != 4 || est.Preferencias.Version != 1 {
		t.Fatalf("estado %+v", est)
	}
	if len(est.Usuarios) != 1 || est.Usuarios[0].ID != activo {
		t.Fatalf("solo los usuarios que existen en el IdP: %+v", est.Usuarios)
	}
	v := aplicacion.VistaEstadoTenant(est)
	if v.Tasas[0].Porcentaje != "18.00" || v.Usuarios[0].UsuarioID != activo || v.Modulos.Version != 4 {
		t.Fatalf("vista %+v", v)
	}
	if len(e.m.eventos)+len(e.m.auditoria) != 0 {
		t.Fatal("una lectura no audita ni publica")
	}
}

func TestObtenerEstadoTenant_SinTenant(t *testing.T) {
	e := nuevoEscenario(t)
	if _, err := e.s.ObtenerEstadoTenant(t.Context()); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatalf("err = %v", err)
	}
}

// --- SolicitarSnapshots ---

func dosTenants(t *testing.T) (multi, *aplicacion.Servicio, uuid.UUID, uuid.UUID) {
	t.Helper()
	a, b := uuid.MustParse("01938f00-0000-7000-8000-0000000000a1"), uuid.MustParse("01938f00-0000-7000-8000-0000000000b2")
	mm := multi{a: nuevaMemoria(a), b: nuevaMemoria(b)}
	mm[b].empresa.Version = 7
	return mm, aplicacion.NuevoServicio(mm, identidad.NuevaMemoria(), aplicacion.ConReloj(reloj)), a, b
}

func TestSolicitarSnapshots_Todos(t *testing.T) {
	mm, s, a, b := dosTenants(t)
	n, err := s.SolicitarSnapshots(t.Context(), nil)
	if err != nil || n != 2 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	for tid, version := range map[uuid.UUID]int{a: 1, b: 7} {
		evs := mm[tid].eventos
		if len(evs) != 1 || evs[0].Tipo != aplicacion.TipoOrganizacionSnapshot || evs[0].Agregado != tid || evs[0].Version != version {
			t.Fatalf("tenant %s: eventos %+v", tid, evs)
		}
		if d, ok := evs[0].Data.(aplicacion.EstadoTenantVista); !ok || d.Empresa.ID != tid {
			t.Fatalf("data %#v", evs[0].Data)
		}
	}
}

func TestSolicitarSnapshots_Algunos(t *testing.T) {
	mm, s, a, b := dosTenants(t)
	if n, err := s.SolicitarSnapshots(t.Context(), []uuid.UUID{b, b}); err != nil || n != 1 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	if len(mm[a].eventos) != 0 || len(mm[b].eventos) != 1 {
		t.Fatal("solo el tenant pedido, una vez")
	}
	// Un tenant que no existe: 404 sin encolar nada.
	if _, err := s.SolicitarSnapshots(t.Context(), []uuid.UUID{a, uuid.New()}); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("err = %v", err)
	}
	if len(mm[a].eventos) != 0 {
		t.Fatal("con un tenant inexistente no se encola ninguno")
	}
}

func TestSolicitarSnapshots_FalloDeUnTenant(t *testing.T) {
	mm, s, a, b := dosTenants(t)
	mm[b].fallo = errors.New("outbox caído")
	n, err := s.SolicitarSnapshots(t.Context(), []uuid.UUID{a, b})
	if err == nil || n != 1 || len(mm[a].eventos) != 1 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
}
