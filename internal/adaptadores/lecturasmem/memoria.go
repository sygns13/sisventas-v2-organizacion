// Package lecturasmem: doble en memoria de aplicacion.Lecturas para las
// pruebas de aplicación y del subgrafo (como identidad.Memoria). Separa los
// datos por el tenant del contexto, como RLS, y cuenta las llamadas por
// método (prueba de lotes del DataLoader).
package lecturasmem

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Tenant: datos de una empresa.
type Tenant struct {
	Empresa          dominio.Empresa
	Establecimientos []dominio.Establecimiento
	Tasas            []dominio.TasaImpuesto
	Modulos          dominio.Modulos
	Preferencias     *dominio.Preferencias
	Usuarios         []dominio.UsuarioEmpresa
}

// Memoria implementa aplicacion.Lecturas.
type Memoria struct {
	mu       sync.Mutex
	tenants  map[uuid.UUID]*Tenant
	distr    []dominio.Distrito
	tipos    []dominio.TipoDocumento
	llamadas map[string]int
	// Fallar: si no es nil, todas las llamadas devuelven este error.
	Fallar error
}

var _ aplicacion.Lecturas = (*Memoria)(nil)

// Nueva crea el doble con los distritos y tipos de documento dados.
func Nueva(distritos []dominio.Distrito, tipos []dominio.TipoDocumento) *Memoria {
	return &Memoria{tenants: map[uuid.UUID]*Tenant{}, distr: distritos, tipos: tipos, llamadas: map[string]int{}}
}

// Sembrar fija los datos de un tenant.
func (m *Memoria) Sembrar(t Tenant) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tenants[t.Empresa.ID] = &t
}

// Llamadas: veces que se llamó al método.
func (m *Memoria) Llamadas(metodo string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.llamadas[metodo]
}

// ErrSinTenant: llamada del tenant sin tenant en el contexto.
var ErrSinTenant = errors.New("lecturasmem: sin tenant")

func (m *Memoria) entrar(metodo string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas[metodo]++
	return m.Fallar
}

func (m *Memoria) tenant(ctx context.Context, metodo string) (*Tenant, error) {
	if err := m.entrar(metodo); err != nil {
		return nil, err
	}
	id, ok := tenant.From(ctx)
	if !ok {
		return nil, ErrSinTenant
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tenants[id]
	if t == nil {
		t = &Tenant{}
	}
	return t, nil
}

func filtrar[T any](v []T, ok func(T) bool) []T {
	out := []T{}
	for _, x := range v {
		if ok(x) {
			out = append(out, x)
		}
	}
	return out
}

func (m *Memoria) EmpresasPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Empresa, error) {
	t, err := m.tenant(ctx, "EmpresasPorID")
	if err != nil {
		return nil, err
	}
	if t.Empresa.ID != uuid.Nil && slices.Contains(ids, t.Empresa.ID) {
		return []dominio.Empresa{t.Empresa}, nil
	}
	return []dominio.Empresa{}, nil
}

func (m *Memoria) Establecimientos(ctx context.Context, activos *bool) ([]dominio.Establecimiento, error) {
	t, err := m.tenant(ctx, "Establecimientos")
	if err != nil {
		return nil, err
	}
	return filtrar(t.Establecimientos, func(e dominio.Establecimiento) bool { return activos == nil || e.Activo == *activos }), nil
}

func (m *Memoria) EstablecimientosPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Establecimiento, error) {
	t, err := m.tenant(ctx, "EstablecimientosPorID")
	if err != nil {
		return nil, err
	}
	return filtrar(t.Establecimientos, func(e dominio.Establecimiento) bool { return slices.Contains(ids, e.ID) }), nil
}

func (m *Memoria) EstablecimientosDeUsuarios(ctx context.Context, usuarios []string) (map[string][]dominio.Establecimiento, error) {
	t, err := m.tenant(ctx, "EstablecimientosDeUsuarios")
	if err != nil {
		return nil, err
	}
	out := map[string][]dominio.Establecimiento{}
	for _, u := range t.Usuarios {
		if !slices.Contains(usuarios, u.ID) || u.Establecimientos.Todos {
			continue
		}
		for _, e := range t.Establecimientos {
			if slices.Contains(u.Establecimientos.IDs, e.ID) {
				out[u.ID] = append(out[u.ID], e)
			}
		}
	}
	return out, nil
}

func (m *Memoria) MisEstablecimientos(ctx context.Context, usuario string) ([]dominio.Establecimiento, error) {
	t, err := m.tenant(ctx, "MisEstablecimientos")
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(t.Usuarios, func(u dominio.UsuarioEmpresa) bool { return u.ID == usuario })
	if i < 0 || (t.Usuarios[i].Estado != dominio.EstadoActivo && t.Usuarios[i].Estado != dominio.EstadoInvitado) {
		return []dominio.Establecimiento{}, nil
	}
	u := t.Usuarios[i]
	return filtrar(t.Establecimientos, func(e dominio.Establecimiento) bool {
		return e.Activo && (u.Establecimientos.Todos || slices.Contains(u.Establecimientos.IDs, e.ID))
	}), nil
}

func (m *Memoria) Tasas(ctx context.Context) ([]dominio.TasaImpuesto, error) {
	t, err := m.tenant(ctx, "Tasas")
	if err != nil {
		return nil, err
	}
	return slices.Clone(t.Tasas), nil
}

func (m *Memoria) Modulos(ctx context.Context) (dominio.Modulos, error) {
	t, err := m.tenant(ctx, "Modulos")
	if err != nil {
		return dominio.Modulos{}, err
	}
	return t.Modulos, nil
}

func (m *Memoria) Preferencias(ctx context.Context) (dominio.Preferencias, error) {
	t, err := m.tenant(ctx, "Preferencias")
	if err != nil {
		return dominio.Preferencias{}, err
	}
	if t.Preferencias == nil {
		return dominio.PreferenciasPredeterminadas(), nil
	}
	return *t.Preferencias, nil
}

// coincide interpreta el patrón ILIKE de aplicacion.PatronILIKE.
func coincide(patron string, u dominio.UsuarioEmpresa) bool {
	texto := strings.NewReplacer(`\%`, "%", `\_`, "_", `\\`, `\`).Replace(strings.Trim(patron, "%"))
	texto = strings.ToLower(texto)
	campos := []string{u.Nombres + " " + u.Apellidos, u.Apellidos + " " + u.Nombres, u.Email}
	if u.NumeroDocumento != nil {
		campos = append(campos, *u.NumeroDocumento)
	}
	for _, c := range campos {
		if strings.Contains(strings.ToLower(c), texto) {
			return true
		}
	}
	return false
}

func (m *Memoria) Usuarios(ctx context.Context, patron string, limite, desde int) ([]dominio.UsuarioEmpresa, int, error) {
	t, err := m.tenant(ctx, "Usuarios")
	if err != nil {
		return nil, 0, err
	}
	todos := filtrar(t.Usuarios, func(u dominio.UsuarioEmpresa) bool { return coincide(patron, u) })
	slices.SortFunc(todos, func(a, b dominio.UsuarioEmpresa) int {
		return strings.Compare(a.Apellidos+" "+a.Nombres+" "+a.ID, b.Apellidos+" "+b.Nombres+" "+b.ID)
	})
	if desde >= len(todos) {
		return []dominio.UsuarioEmpresa{}, len(todos), nil
	}
	return todos[desde:min(desde+limite, len(todos))], len(todos), nil
}

func (m *Memoria) UsuariosPorID(ctx context.Context, ids []string) ([]dominio.UsuarioEmpresa, error) {
	t, err := m.tenant(ctx, "UsuariosPorID")
	if err != nil {
		return nil, err
	}
	return filtrar(t.Usuarios, func(u dominio.UsuarioEmpresa) bool { return slices.Contains(ids, u.ID) }), nil
}

func (m *Memoria) Departamentos(context.Context) ([]dominio.Departamento, error) {
	if err := m.entrar("Departamentos"); err != nil {
		return nil, err
	}
	out := []dominio.Departamento{}
	for _, d := range m.distr {
		if !slices.Contains(out, d.Provincia.Departamento) {
			out = append(out, d.Provincia.Departamento)
		}
	}
	return out, nil
}

func (m *Memoria) Provincias(_ context.Context, departamento string) ([]dominio.Provincia, error) {
	if err := m.entrar("Provincias"); err != nil {
		return nil, err
	}
	out := []dominio.Provincia{}
	for _, d := range m.distr {
		if d.Provincia.Departamento.Codigo == departamento && !slices.Contains(out, d.Provincia) {
			out = append(out, d.Provincia)
		}
	}
	return out, nil
}

func (m *Memoria) Distritos(_ context.Context, provincia string) ([]dominio.Distrito, error) {
	if err := m.entrar("Distritos"); err != nil {
		return nil, err
	}
	return filtrar(m.distr, func(d dominio.Distrito) bool { return d.Provincia.Codigo == provincia }), nil
}

func (m *Memoria) DistritosPorUbigeo(_ context.Context, ubigeos []string) ([]dominio.Distrito, error) {
	if err := m.entrar("DistritosPorUbigeo"); err != nil {
		return nil, err
	}
	return filtrar(m.distr, func(d dominio.Distrito) bool { return slices.Contains(ubigeos, d.Ubigeo) }), nil
}

func (m *Memoria) TiposDocumento(context.Context) ([]dominio.TipoDocumento, error) {
	if err := m.entrar("TiposDocumento"); err != nil {
		return nil, err
	}
	return slices.Clone(m.tipos), nil
}

func (m *Memoria) TiposDocumentoPorCodigo(_ context.Context, codigos []string) ([]dominio.TipoDocumento, error) {
	if err := m.entrar("TiposDocumentoPorCodigo"); err != nil {
		return nil, err
	}
	return filtrar(m.tipos, func(t dominio.TipoDocumento) bool { return slices.Contains(codigos, t.Codigo) }), nil
}
