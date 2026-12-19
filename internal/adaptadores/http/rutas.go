// Package httpapi expone los comandos REST del servicio
// (contratos/openapi/organizacion.v1.yaml, design §3.1) con errores RFC 9457.
// Las lecturas van por el subgrafo GraphQL (T8), montado en POST /graphql
// con la misma autenticación (Opciones.GraphQL).
package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// Prefijo de las rutas detrás de Traefik (PathPrefix /api/organizacion).
const Prefijo = "/api/organizacion"

// Opciones de las rutas.
type Opciones struct {
	// Autenticacion: auth.HTTPMiddleware(verificador) (obligatorio). Valida
	// el JWT aunque la petición no venga por Traefik (ADR-019) y deja el
	// tenant del token en el contexto. La política de permisos va en el
	// verificador (permisos.Politica()).
	Autenticacion func(http.Handler) http.Handler
	// Idempotencia: middleware Idempotency-Key (idem.Middleware) para las
	// altas (obligatorio).
	Idempotencia func(http.Handler) http.Handler
	// Organizacion: casos de uso (aplicacion.NuevoServicio) (obligatorio).
	Organizacion Organizacion
	// GraphQL: subgrafo de lectura (graphqlapi.Handler), en POST
	// RutaGraphQL detrás de Autenticacion y RequiereEmpresa; fuera de
	// Prefijo, así que Traefik no lo expone (solo lo llama el router).
	// nil = sin subgrafo.
	GraphQL http.Handler
}

// RutaGraphQL: routing_url del subgrafo en el supergrafo
// (http://organizacion:8080/graphql).
const RutaGraphQL = "/graphql"

// Rutas registra las rutas del servicio en r (httpx.NewServer). Todo lo que
// cuelga de Prefijo exige JWT válido y empresa activa (RequiereEmpresa),
// incluso las rutas inexistentes (404) y los métodos no admitidos (405).
func Rutas(opt Opciones) func(r chi.Router) {
	switch {
	case opt.Autenticacion == nil:
		panic("httpapi: falta Opciones.Autenticacion (auth.HTTPMiddleware)")
	case opt.Idempotencia == nil:
		panic("httpapi: falta Opciones.Idempotencia (idem.Middleware)")
	case opt.Organizacion == nil:
		panic("httpapi: falta Opciones.Organizacion (aplicacion.NuevoServicio)")
	}
	h := handlers{org: opt.Organizacion}
	configurar := auth.Require(permisos.Configurar)
	gestionar := auth.Require(permisos.GestionarUsuarios)
	return func(r chi.Router) {
		if opt.GraphQL != nil {
			r.With(opt.Autenticacion, RequiereEmpresa).Post(RutaGraphQL, opt.GraphQL.ServeHTTP)
		}
		r.Route(Prefijo, func(r chi.Router) {
			r.Use(opt.Autenticacion, RequiereEmpresa)
			// Antes de las subrutas: chi copia el manejador a los subrouters.
			r.MethodNotAllowed(metodoNoAdmitido)

			r.With(configurar).Put("/empresa", h.modificarEmpresa)
			// Sin DELETE (ORG-R3) ni mutaciones por GET (L4): 405.
			r.Route("/establecimientos", func(r chi.Router) {
				r.Use(configurar)
				r.With(opt.Idempotencia).Post("/", h.crearEstablecimiento)
				r.Put("/{id}", h.modificarEstablecimiento)
				r.Post("/{id}/activar", h.cambiarEstado(true))
				r.Post("/{id}/desactivar", h.cambiarEstado(false))
			})
			// H-ORG-04: sin DELETE; una tasa vigente se cierra (ORG-R4).
			r.Route("/tasas-impuesto", func(r chi.Router) {
				r.Use(configurar)
				r.With(opt.Idempotencia).Post("/", h.registrarTasa)
				r.Put("/{id}", h.modificarTasa)
				r.Post("/{id}/cerrar-vigencia", h.cerrarVigencia)
			})
			r.With(configurar).Put("/modulos", h.modificarModulos)
			r.With(configurar).Put("/preferencias", h.modificarPreferencias)
			// H-ORG-07: sin DELETE (se desactiva); lecturas por GraphQL (T8).
			r.Route("/usuarios", func(r chi.Router) {
				r.Use(gestionar)
				r.With(opt.Idempotencia).Post("/", h.crearUsuario)
				r.Put("/{id}", h.modificarUsuario)
				r.Post("/{id}/activar", h.activarUsuario)
				r.Post("/{id}/desactivar", h.desactivarUsuario)
				r.Post("/{id}/reenviar-invitacion", h.reenviarInvitacion)
				r.Post("/{id}/restablecer-mfa", h.restablecerMfa)
			})

			// En el subrouter de Prefijo, chi atiende NotFound y MethodNotAllowed
			// después de sus middlewares: una ruta desconocida también exige token.
			// (Una ruta comodín "/*" ocultaría el 405 de PUT /empresa.)
			r.NotFound(func(w http.ResponseWriter, r *http.Request) {
				problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
			})
		})
	}
}

func metodoNoAdmitido(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.New(http.StatusMethodNotAllowed, "Método no admitido en este recurso."))
}
