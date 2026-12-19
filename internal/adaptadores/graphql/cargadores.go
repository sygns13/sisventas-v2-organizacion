package graphqlapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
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
// su resolver precarga el lote desde una goroutine (cargarVarios); la espera
// solo agrupa lo que gqlgen pide en paralelo fuera de ellas (GQL-R2).
var esperaLote = 3 * time.Millisecond

// cargadores: DataLoader por petición (el caché vive lo que la petición; el
// tenant es el del contexto de la petición, ADR-005).
type cargadores struct {
	empresas         *dataloadgen.Loader[uuid.UUID, dominio.Empresa]
	establecimientos *dataloadgen.Loader[uuid.UUID, dominio.Establecimiento]
	usuarios         *dataloadgen.Loader[string, dominio.UsuarioEmpresa]
	deUsuario        *dataloadgen.Loader[string, []dominio.Establecimiento]
	distritos        *dataloadgen.Loader[string, dominio.Distrito]
	tiposDocumento   *dataloadgen.Loader[string, dominio.TipoDocumento]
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
	op := dataloadgen.WithWait(esperaLote)
	return &cargadores{
		empresas: dataloadgen.NewMappedLoader(porClave(l.EmpresasPorID,
			func(e dominio.Empresa) uuid.UUID { return e.ID }), op),
		establecimientos: dataloadgen.NewMappedLoader(porClave(l.EstablecimientosPorID,
			func(e dominio.Establecimiento) uuid.UUID { return e.ID }), op),
		usuarios: dataloadgen.NewMappedLoader(porClave(l.UsuariosPorID,
			func(u dominio.UsuarioEmpresa) string { return u.ID }), op),
		deUsuario: dataloadgen.NewMappedLoader(l.EstablecimientosDeUsuarios, op),
		distritos: dataloadgen.NewMappedLoader(porClave(l.DistritosPorUbigeo,
			func(d dominio.Distrito) string { return d.Ubigeo }), op),
		tiposDocumento: dataloadgen.NewMappedLoader(porClave(l.TiposDocumentoPorCodigo,
			func(t dominio.TipoDocumento) string { return t.Codigo }), op),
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
func buscar[K comparable, V any](ctx context.Context, l *dataloadgen.Loader[K, V], k K) (v V, ok bool, err error) {
	v, err = l.Load(ctx, k)
	if errors.Is(err, dataloadgen.ErrNotFound) {
		return v, false, nil
	}
	return v, err == nil, err
}

// cargarVarios pone todas las claves en el lote del DataLoader desde una
// sola goroutine (un lote determinista, sin depender de que las goroutines
// de gqlgen lleguen dentro de EsperaLote) y devuelve un valor por clave
// (nil si no existe en el tenant).
func cargarVarios[K comparable, V any](ctx context.Context, l *dataloadgen.Loader[K, V], ks []K) ([]*V, error) {
	thunks := make([]func() (V, error), len(ks))
	for i, k := range ks {
		thunks[i] = l.LoadThunk(ctx, k)
	}
	out := make([]*V, len(ks))
	for i, th := range thunks {
		v, err := th()
		switch {
		case err == nil:
			out[i] = &v
		case !errors.Is(err, dataloadgen.ErrNotFound):
			return nil, err
		}
	}
	return out, nil
}

// porIDs: cargarVarios con ids de texto; un id que conv no acepta no existe.
func porIDs[K comparable, V any](ctx context.Context, l *dataloadgen.Loader[K, V], ids []string, conv func(string) (K, bool)) ([]*V, error) {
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

// precargar: un lote con las claves únicas (los resolvers de campo las
// encuentran en el caché). Los errores los informa el resolver del campo.
func precargar[K comparable, V any](ctx context.Context, l *dataloadgen.Loader[K, V], ks []K) {
	unicas := make([]K, 0, len(ks))
	vistas := make(map[K]bool, len(ks))
	for _, k := range ks {
		if !vistas[k] {
			vistas[k] = true
			unicas = append(unicas, k)
		}
	}
	if len(unicas) > 0 {
		_, _ = cargarVarios(ctx, l, unicas)
	}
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
