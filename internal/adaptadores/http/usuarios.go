package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// actorUsuarios: sub y roles del token en el tenant activo (IDN-R4).
func actorUsuarios(r *http.Request) aplicacion.Actor {
	p, _ := auth.FromContext(r.Context())
	return aplicacion.Actor{Sub: p.Sub, Roles: p.Roles}
}

// idUsuario lee {id} (sub del IdP, UUID); otro formato no existe (404).
func idUsuario(r *http.Request) (string, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return "", dominio.ErrNoEncontrado
	}
	return id.String(), nil
}

// asignacionJSON = AsignacionEstablecimientos del contrato.
type asignacionJSON struct {
	Todos *bool       `json:"todos"`
	IDs   []uuid.UUID `json:"ids"`
}

// usuarioCambioJSON = UsuarioCambio del contrato (sin email ni contraseña:
// el email es del IdP y la contraseña la fija el usuario).
type usuarioCambioJSON struct {
	Nombres          *string         `json:"nombres"`
	Apellidos        *string         `json:"apellidos"`
	TipoDocumento    *string         `json:"tipoDocumento"`
	NumeroDocumento  *string         `json:"numeroDocumento"`
	Telefono         *string         `json:"telefono"`
	Roles            []string        `json:"roles"`
	Establecimientos *asignacionJSON `json:"establecimientos"`
}

func (j usuarioCambioJSON) dominio(errs dominio.Errores) dominio.DatosUsuario {
	obligatorios(errs, map[string]bool{
		"nombres": j.Nombres == nil, "apellidos": j.Apellidos == nil, "roles": j.Roles == nil,
		"establecimientos": j.Establecimientos == nil || j.Establecimientos.Todos == nil || j.Establecimientos.IDs == nil,
	})
	if len(errs) > 0 {
		return dominio.DatosUsuario{}
	}
	return dominio.DatosUsuario{
		Nombres: *j.Nombres, Apellidos: *j.Apellidos, TipoDocumento: j.TipoDocumento,
		NumeroDocumento: j.NumeroDocumento, Telefono: j.Telefono, Roles: j.Roles,
		Establecimientos: dominio.Asignacion{Todos: *j.Establecimientos.Todos, IDs: j.Establecimientos.IDs},
	}
}

// usuarioNuevoJSON = UsuarioNuevo del contrato. Un campo password (u otro
// desconocido) → 422: la API no recibe contraseñas (H-ORG-07).
type usuarioNuevoJSON struct {
	Email *string `json:"email"`
	usuarioCambioJSON
}

// POST /usuarios (H-ORG-07), con Idempotency-Key.
func (h handlers) crearUsuario(w http.ResponseWriter, r *http.Request) {
	var j usuarioNuevoJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{"email": j.Email == nil})
	d := j.dominio(errs)
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	res, err := h.org.CrearUsuario(r.Context(), actorUsuarios(r), dominio.UsuarioNuevo{Email: *j.Email, DatosUsuario: d})
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/usuarios/"+res.Usuario.ID)
	escribirJSON(w, r, http.StatusCreated, res.Usuario.Version, aplicacion.UsuarioCreadoVista{
		UsuarioVista: aplicacion.VistaUsuario(res.Usuario), YaRegistradoEnIdp: res.YaRegistrado,
	})
}

// PUT /usuarios/{id} (H-ORG-07, H-ORG-08).
func (h handlers) modificarUsuario(w http.ResponseWriter, r *http.Request) {
	id, err := idUsuario(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j usuarioCambioJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	d := j.dominio(errs)
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	u, err := h.org.ModificarUsuario(r.Context(), actorUsuarios(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, u.Version, aplicacion.VistaUsuario(u))
}

// accionUsuario: POST /usuarios/{id}/<accion> → 204.
func accionUsuario(fn func(r *http.Request, actor aplicacion.Actor, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idUsuario(r)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		if err := fn(r, actorUsuarios(r), id); err != nil {
			escribirError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h handlers) activarUsuario(w http.ResponseWriter, r *http.Request) {
	accionUsuario(func(r *http.Request, a aplicacion.Actor, id string) error {
		return h.org.ActivarUsuario(r.Context(), a, id)
	})(w, r)
}

func (h handlers) desactivarUsuario(w http.ResponseWriter, r *http.Request) {
	accionUsuario(func(r *http.Request, a aplicacion.Actor, id string) error {
		return h.org.DesactivarUsuario(r.Context(), a, id)
	})(w, r)
}

func (h handlers) reenviarInvitacion(w http.ResponseWriter, r *http.Request) {
	accionUsuario(func(r *http.Request, a aplicacion.Actor, id string) error {
		return h.org.ReenviarInvitacion(r.Context(), a, id)
	})(w, r)
}

func (h handlers) restablecerMfa(w http.ResponseWriter, r *http.Request) {
	accionUsuario(func(r *http.Request, a aplicacion.Actor, id string) error {
		return h.org.RestablecerMfa(r.Context(), a, id)
	})(w, r)
}
