package graphqlapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vikstrous/dataloadgen"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/graphql/modelo"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// esperaLote: cuánto junta claves cada DataLoader antes de consultar. Las
// listas (páginas, establecimientos, _entities) no dependen de esta espera:
// su resolver pone todas sus claves juntas en el lote (cargarVarios); la espera
// solo agrupa lo que gqlgen pide en paralelo fuera de ellas (GQL-R2).
var esperaLote = 3 * time.Millisecond

// cargador: DataLoader con caché por clave cuya unidad es el grupo de claves
// de una llamada, no cada clave. Encolarlas una a una partía el lote si la
// goroutine se pausaba más que esperaLote a mitad de la lista.
type cargador[K comparable, V any] struct {
	dl    *dataloadgen.Loader[*[]K, map[K]V]
	mu    sync.Mutex
	cache map[K]func() (map[K]V, error) // el lote donde está cada clave pedida
}

func nuevoCargador[K comparable, V any](leer func(context.Context, []K) (map[K]V, error)) *cargador[K, V] {
	return &cargador[K, V]{cache: map[K]func() (map[K]V, error){}, dl: dataloadgen.NewMappedLoader(
		func(ctx context.Context, grupos []*[]K) (map[*[]K]map[K]V, error) {
			var ks []K // sin repetidas: cada clave se pide una sola vez (cache)
			for _, g := range grupos {
				ks = append(ks, *g...)
			}
			vs, err := leer(ctx, ks)
			if err != nil {
				return nil, err
			}
			out := make(map[*[]K]map[K]V, len(grupos))
			for _, g := range grupos {
				out[g] = vs
			}
			return out, nil
		}, dataloadgen.WithWait(esperaLote))}
}

// lotes: el lote de cada clave; las que nadie pidió antes entran juntas en uno.
func (c *cargador[K, V]) lotes(ctx context.Context, ks []K) []func() (map[K]V, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	nuevas := new([]K)
	vistas := map[K]bool{}
	for _, k := range ks {
		if c.cache[k] == nil && !vistas[k] {
			vistas[k] = true
			*nuevas = append(*nuevas, k)
		}
	}
	if len(*nuevas) > 0 {
		lote := c.dl.LoadThunk(ctx, nuevas)
		for _, k := range *nuevas {
			c.cache[k] = lote
		}
	}
	out := make([]func() (map[K]V, error), len(ks))
	for i, k := range ks {
		out[i] = c.cache[k]
	}
	return out
}

// cargadores: DataLoader por petición (el caché vive lo que la petición; el
// tenant es el del contexto de la petición, ADR-005).
type cargadores struct {
	empresas         *cargador[uuid.UUID, dominio.Empresa]
	establecimientos *cargador[uuid.UUID, dominio.Establecimiento]
	usuarios         *cargador[string, dominio.UsuarioEmpresa]
	deUsuario        *cargador[string, []dominio.Establecimiento]
	distritos        *cargador[string, dominio.Distrito]
	tiposDocumento   *cargador[string, dominio.TipoDocumento]
}

// porClave arma el lote de un DataLoader a partir de una lectura por ids.
func porClave[K comparable, V any](leer func(context.Context, []K) ([]V, error), clave func(V) K) func(context.Context, []K) (map[K]V, error) {
	return func(ctx context.Context, ks []K) (map[K]V, error) {
		vs, err := leer(ctx, ks)
		if err != nil {
			return nil, err
		}
		m := make(map[K]V, len(vs))
		for _, v := range vs {
			m[clave(v)] = v
		}
		return m, nil
	}
}

func nuevosCargadores(l aplicacion.Lecturas) *cargadores {
	return &cargadores{
		empresas: nuevoCargador(porClave(l.EmpresasPorID,
			func(e dominio.Empresa) uuid.UUID { return e.ID })),
		establecimientos: nuevoCargador(porClave(l.EstablecimientosPorID,
			func(e dominio.Establecimiento) uuid.UUID { return e.ID })),
		usuarios: nuevoCargador(porClave(l.UsuariosPorID,
			func(u dominio.UsuarioEmpresa) string { return u.ID })),
		deUsuario: nuevoCargador(l.EstablecimientosDeUsuarios),
		distritos: nuevoCargador(porClave(l.DistritosPorUbigeo,
			func(d dominio.Distrito) string { return d.Ubigeo })),
		tiposDocumento: nuevoCargador(porClave(l.TiposDocumentoPorCodigo,
			func(t dominio.TipoDocumento) string { return t.Codigo })),
	}
}

type claveCargadores struct{}

// conCargadores pone DataLoader nuevos en el contexto de cada petición.
func conCargadores(l aplicacion.Lecturas, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), claveCargadores{}, nuevosCargadores(l))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func cargadoresDe(ctx context.Context) *cargadores {
	c, _ := ctx.Value(claveCargadores{}).(*cargadores)
	return c
}

// buscar carga una clave; ok = false si no existe (en el tenant).
func buscar[K comparable, V any](ctx context.Context, l *cargador[K, V], k K) (v V, ok bool, err error) {
	vs, err := l.lotes(ctx, []K{k})[0]()
	if err != nil {
		return v, false, err
	}
	v, ok = vs[k]
	return v, ok, nil
}

// cargarVarios pide todas las claves en un mismo lote y devuelve un valor por
// clave (nil si no existe en el tenant).
func cargarVarios[K comparable, V any](ctx context.Context, l *cargador[K, V], ks []K) ([]*V, error) {
	out := make([]*V, len(ks))
	for i, lote := range l.lotes(ctx, ks) {
		vs, err := lote()
		if err != nil {
			return nil, err
		}
		if v, ok := vs[ks[i]]; ok {
			out[i] = &v
		}
	}
	return out, nil
}

// porIDs: cargarVarios con ids de texto; un id que conv no acepta no existe.
func porIDs[K comparable, V any](ctx context.Context, l *cargador[K, V], ids []string, conv func(string) (K, bool)) ([]*V, error) {
	ks := make([]K, 0, len(ids))
	pos := make([]int, len(ids))
	for i, id := range ids {
		pos[i] = -1
		if k, ok := conv(id); ok {
			pos[i] = len(ks)
			ks = append(ks, k)
		}
	}
	vs, err := cargarVarios(ctx, l, ks)
	if err != nil {
		return nil, err
	}
	out := make([]*V, len(ids))
	for i, p := range pos {
		if p >= 0 {
			out[i] = vs[p]
		}
	}
	return out, nil
}

func idsDe[T any](reps []T, id func(T) string) []string {
	out := make([]string, len(reps))
	for i, r := range reps {
		out[i] = id(r)
	}
	return out
}

func uuidDe(s string) (uuid.UUID, bool) {
	u, err := uuid.Parse(s)
	return u, err == nil
}

func textoDe(s string) (string, bool) { return s, true }

// pedido informa si la selección del campo actual incluye la ruta de
// campos; tipos[i] es el tipo del objeto donde se busca ruta[i] (para los
// fragmentos "... on Tipo"). Evita precargar lo que la consulta no pide.
func pedido(ctx context.Context, tipos []string, ruta ...string) bool {
	fc := graphql.GetFieldContext(ctx)
	if fc == nil || !graphql.HasOperationContext(ctx) {
		return false
	}
	oc := graphql.GetOperationContext(ctx)
	sel := fc.Field.Selections
	for i, nombre := range ruta {
		var sig ast.SelectionSet
		hay := false
		for _, f := range graphql.CollectFields(oc, sel, tipos[i:i+1]) {
			if f.Name == nombre {
				sig, hay = append(sig, f.Selections...), true
			}
		}
		if !hay {
			return false
		}
		sel = sig
	}
	return true
}

// precargar: cargarVarios sin resultado (los resolvers de campo encuentran las
// claves en el caché). Los errores los informa el resolver del campo.
func precargar[K comparable, V any](ctx context.Context, l *cargador[K, V], ks []K) {
	_, _ = cargarVarios(ctx, l, ks)
}

// precargarUbigeos: los distritos de una lista de establecimientos, si la
// consulta pide su ubigeo (tipo: el del objeto que contiene ubigeo).
func precargarUbigeos(ctx context.Context, es []*modelo.Establecimiento, tipo string, ruta ...string) {
	if !pedido(ctx, tiposDe(ruta, tipo), append(slices.Clone(ruta), "ubigeo")...) {
		return
	}
	ubigeos := make([]string, 0, len(es))
	for _, e := range es {
		if e != nil {
			ubigeos = append(ubigeos, e.UbigeoCodigo)
		}
	}
	precargar(ctx, cargadoresDe(ctx).distritos, ubigeos)
}

// tiposDe: el tipo del objeto de cada campo de ruta y, al final, tipo.
func tiposDe(ruta []string, tipo string) []string {
	t := make([]string, 0, len(ruta)+1)
	for _, r := range ruta {
		t = append(t, tiposRuta[r])
	}
	return append(t, tipo)
}

// tiposRuta: tipo del objeto que contiene cada campo de las rutas de
// precarga.
var tiposRuta = map[string]string{"items": "UsuarioEmpresaPagina", "establecimientos": "UsuarioEmpresa"}

// precargarUsuarios: tipos de documento y establecimientos (con su ubigeo)
// de una lista de usuarios, según lo que pida la consulta. ruta: dónde están
// los usuarios dentro del campo actual ("items" en la página).
func precargarUsuarios(ctx context.Context, us []*modelo.UsuarioEmpresa, tipo string, ruta ...string) {
	c := cargadoresDe(ctx)
	tipos := tiposDe(ruta, tipo)
	if pedido(ctx, tipos, append(slices.Clone(ruta), "tipoDocumento")...) {
		var codigos []string
		for _, u := range us {
			if u != nil && u.TipoDocumento != nil {
				codigos = append(codigos, *u.TipoDocumento)
			}
		}
		precargar(ctx, c.tiposDocumento, codigos)
	}
	if !pedido(ctx, tipos, append(slices.Clone(ruta), "establecimientos")...) {
		return
	}
	var ids []string
	for _, u := range us {
		if u != nil && !u.TodosEstablecimientos {
			ids = append(ids, u.ID)
		}
	}
	listas, err := cargarVarios(ctx, c.deUsuario, ids)
	if err != nil {
		return
	}
	var es []*modelo.Establecimiento
	for _, l := range listas {
		if l != nil {
			es = append(es, modelo.DeEstablecimientos(*l)...)
		}
	}
	precargarUbigeos(ctx, es, "Establecimiento", append(slices.Clone(ruta), "establecimientos")...)
}

// distrito resuelve un ubigeo con su provincia y departamento (una consulta
// por lote).
func distrito(ctx context.Context, ubigeo string) (*dominio.Distrito, error) {
	d, ok, err := buscar(ctx, cargadoresDe(ctx).distritos, ubigeo)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errUbigeo
	}
	return &d, nil
}

// errUbigeo: un ubigeo de la empresa o del establecimiento que no está en el
// catálogo (las FK lo impiden; si pasa es un error interno).
var errUbigeo = errors.New("graphql: ubigeo fuera del catálogo")
