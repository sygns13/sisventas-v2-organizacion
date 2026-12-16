package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Organizacion son los casos de uso que exponen estas rutas
// (*aplicacion.Servicio).
type Organizacion interface {
	ModificarEmpresa(ctx context.Context, actor string, version int, c dominio.CambioEmpresa) (dominio.Empresa, error)
	CrearEstablecimiento(ctx context.Context, actor string, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error)
	ModificarEstablecimiento(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error)
	CambiarEstadoEstablecimiento(ctx context.Context, actor string, id uuid.UUID, activo bool) error
	RegistrarTasa(ctx context.Context, actor string, d dominio.DatosTasa) (dominio.TasaImpuesto, error)
	ModificarTasa(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosTasa) (dominio.TasaImpuesto, error)
	CerrarVigenciaTasa(ctx context.Context, actor string, id uuid.UUID, version int, hasta time.Time) (dominio.TasaImpuesto, error)
	ModificarModulos(ctx context.Context, actor string, version int, e dominio.EstadoModulos) (dominio.Modulos, error)
	ModificarPreferencias(ctx context.Context, actor string, version int, d dominio.DatosPreferencias) (dominio.Preferencias, error)
	CrearUsuario(ctx context.Context, actor aplicacion.Actor, n dominio.UsuarioNuevo) (aplicacion.UsuarioCreado, error)
	ModificarUsuario(ctx context.Context, actor aplicacion.Actor, id string, version int, d dominio.DatosUsuario) (dominio.UsuarioEmpresa, error)
	ActivarUsuario(ctx context.Context, actor aplicacion.Actor, id string) error
	DesactivarUsuario(ctx context.Context, actor aplicacion.Actor, id string) error
	ReenviarInvitacion(ctx context.Context, actor aplicacion.Actor, id string) error
	RestablecerMfa(ctx context.Context, actor aplicacion.Actor, id string) error
}

type handlers struct {
	org Organizacion
}

// actor: sub del token (auditoría, ORG-R8). Las rutas van después de
// auth.HTTPMiddleware, así que el principal siempre está.
func actor(r *http.Request) string {
	p, _ := auth.FromContext(r.Context())
	return p.Sub
}

// empresaCambioJSON = EmpresaCambio del contrato. Punteros: distinguir
// "falta" de "vacío".
type empresaCambioJSON struct {
	RazonSocial     *string `json:"razonSocial"`
	NombreComercial *string `json:"nombreComercial"`
	DireccionFiscal *string `json:"direccionFiscal"`
	Ubigeo          *string `json:"ubigeo"`
	Telefono        *string `json:"telefono"`
	Email           *string `json:"email"`
}

func (j empresaCambioJSON) dominio() (dominio.CambioEmpresa, error) {
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"razonSocial": j.RazonSocial == nil, "direccionFiscal": j.DireccionFiscal == nil, "ubigeo": j.Ubigeo == nil,
	})
	if err := errs.Err(); err != nil {
		return dominio.CambioEmpresa{}, err
	}
	return dominio.CambioEmpresa{
		RazonSocial: *j.RazonSocial, NombreComercial: j.NombreComercial, DireccionFiscal: *j.DireccionFiscal,
		Ubigeo: *j.Ubigeo, Telefono: j.Telefono, Email: j.Email,
	}, nil
}

// PUT /empresa (H-ORG-01).
func (h handlers) modificarEmpresa(w http.ResponseWriter, r *http.Request) {
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j empresaCambioJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	c, err := j.dominio()
	if err != nil {
		escribirError(w, r, err)
		return
	}
	emp, err := h.org.ModificarEmpresa(r.Context(), actor(r), version, c)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, emp.Version, aplicacion.VistaEmpresa(emp))
}

// establecimientoJSON = EstablecimientoDatos del contrato.
type establecimientoJSON struct {
	Nombre                *string `json:"nombre"`
	Codigo                *string `json:"codigo"`
	CodigoSunat           *string `json:"codigoSunat"`
	EsPuntoVenta          *bool   `json:"esPuntoVenta"`
	EsAlmacen             *bool   `json:"esAlmacen"`
	Direccion             *string `json:"direccion"`
	Ubigeo                *string `json:"ubigeo"`
	HeredaDomicilioFiscal *bool   `json:"heredaDomicilioFiscal"`
}

func (j establecimientoJSON) dominio() (dominio.DatosEstablecimiento, error) {
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"nombre": j.Nombre == nil, "codigo": j.Codigo == nil, "codigoSunat": j.CodigoSunat == nil,
		"esPuntoVenta": j.EsPuntoVenta == nil, "esAlmacen": j.EsAlmacen == nil,
		"direccion": j.Direccion == nil, "ubigeo": j.Ubigeo == nil,
	})
	if err := errs.Err(); err != nil {
		return dominio.DatosEstablecimiento{}, err
	}
	return dominio.DatosEstablecimiento{
		Nombre: *j.Nombre, Codigo: *j.Codigo, CodigoSunat: *j.CodigoSunat,
		EsPuntoVenta: *j.EsPuntoVenta, EsAlmacen: *j.EsAlmacen, Direccion: *j.Direccion, Ubigeo: *j.Ubigeo,
		HeredaDomicilioFiscal: j.HeredaDomicilioFiscal != nil && *j.HeredaDomicilioFiscal,
	}, nil
}

func leerEstablecimiento(w http.ResponseWriter, r *http.Request) (dominio.DatosEstablecimiento, error) {
	var j establecimientoJSON
	if err := leerJSON(w, r, &j); err != nil {
		return dominio.DatosEstablecimiento{}, err
	}
	return j.dominio()
}

// POST /establecimientos (H-ORG-03), con Idempotency-Key.
func (h handlers) crearEstablecimiento(w http.ResponseWriter, r *http.Request) {
	d, err := leerEstablecimiento(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	e, err := h.org.CrearEstablecimiento(r.Context(), actor(r), d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/establecimientos/"+e.ID.String())
	escribirJSON(w, r, http.StatusCreated, e.Version, aplicacion.VistaEstablecimiento(e))
}

// PUT /establecimientos/{id} (H-ORG-03).
func (h handlers) modificarEstablecimiento(w http.ResponseWriter, r *http.Request) {
	id, err := idRecurso(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	d, err := leerEstablecimiento(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	e, err := h.org.ModificarEstablecimiento(r.Context(), actor(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, e.Version, aplicacion.VistaEstablecimiento(e))
}

// POST /establecimientos/{id}/activar|desactivar (L4: ya no por GET).
func (h handlers) cambiarEstado(activo bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idRecurso(r)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		if err := h.org.CambiarEstadoEstablecimiento(r.Context(), actor(r), id, activo); err != nil {
			escribirError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
