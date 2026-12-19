package graphqlapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/vikstrous/dataloadgen"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// EsperaLote: cuánto junta claves cada DataLoader antes de consultar. gqlgen
// resuelve en paralelo los ítems de una lista y las entidades de _entities,
// así que llegan juntas (GQL-R2: un lote por nivel, sin N+1).
const EsperaLote = 3 * time.Millisecond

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
	op := dataloadgen.WithWait(EsperaLote)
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

// buscarPorUUID: buscar con un id de texto; un id que no es UUID no existe.
func buscarPorUUID[V any](ctx context.Context, l *dataloadgen.Loader[uuid.UUID, V], id string) (V, bool, error) {
	u, err := uuid.Parse(id)
	if err != nil {
		var cero V
		return cero, false, nil
	}
	return buscar(ctx, l, u)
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
