package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

const maxCuerpo = 64 << 10

var reIfMatch = regexp.MustCompile(`^"([1-9][0-9]{0,8})"$`)

// errPeticion: petición mal formada (400): JSON roto, sin If-Match…
type errPeticion string

func (e errPeticion) Error() string { return string(e) }

// mensajesCampoNoPermitido: campos que el cuerpo no admite con un mensaje
// propio. Cualquier otro campo desconocido (tenantId, empresaId…) → 422
// genérico: el tenant sale del token (ORG-R1).
var mensajesCampoNoPermitido = map[string]string{ //nolint:gosec // G101: mensajes de error, no credenciales
	"ruc":      "El RUC no se puede cambiar por esta API.",
	"password": "La API no recibe contraseñas: el usuario la fija desde la invitación.",
}

// leerJSON decodifica el cuerpo en v sin admitir campos desconocidos
// (additionalProperties: false del contrato).
func leerJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if dec.More() {
			return errPeticion("El cuerpo debe tener un solo objeto JSON.")
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return errPeticion("El cuerpo debe tener un solo objeto JSON.")
		}
		return nil
	}
	var tipo *json.UnmarshalTypeError
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &tipo) && tipo.Field != "":
		return dominio.Validacion(tipo.Field, "Tipo de dato inválido.")
	case errors.As(err, &mbe):
		return &problem.Problem{Status: http.StatusRequestEntityTooLarge, Detail: "El cuerpo de la petición es demasiado grande."}
	}
	if campo, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		campo, _ = strconv.Unquote(campo)
		msg, ok := mensajesCampoNoPermitido[campo]
		if !ok {
			msg = "Campo no permitido."
		}
		return dominio.Validacion(campo, msg)
	}
	return errPeticion("El cuerpo no es un JSON válido.")
}

// obligatorios agrega "Es obligatorio." a cada campo nil.
func obligatorios(errs dominio.Errores, campos map[string]bool) {
	for campo, falta := range campos {
		if falta {
			errs.Agregar(campo, "Es obligatorio.")
		}
	}
}

// leerIfMatch lee la versión de If-Match: "<version>" (design §3.1).
func leerIfMatch(r *http.Request) (int, error) {
	v := r.Header.Get("If-Match")
	if v == "" {
		return 0, errPeticion(`Falta la cabecera If-Match con la versión del recurso (p. ej. "3").`)
	}
	m := reIfMatch.FindStringSubmatch(v)
	if m == nil {
		return 0, errPeticion(`If-Match debe ser la versión entre comillas (p. ej. "3").`)
	}
	n, _ := strconv.Atoi(m[1])
	return n, nil
}

// idRecurso lee {id}; un id que no es UUID no existe (404).
func idRecurso(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil, dominio.ErrNoEncontrado
	}
	return id, nil
}

func etag(version int) string { return fmt.Sprintf("%q", strconv.Itoa(version)) }

// escribirJSON responde v con ETag de la versión.
func escribirJSON(w http.ResponseWriter, r *http.Request, estado, version int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", etag(version))
	w.WriteHeader(estado)
	if _, err := w.Write(b); err != nil {
		slog.DebugContext(r.Context(), "escribir respuesta", slog.Any("error", err))
	}
}

// escribirError traduce los errores de dominio a RFC 9457.
func escribirError(w http.ResponseWriter, r *http.Request, err error) {
	var val *dominio.ErrValidacion
	var pet errPeticion
	var prob *problem.Problem
	switch {
	case errors.As(err, &val):
		p := problem.New(http.StatusUnprocessableEntity, "Revise los campos marcados.").With("errors", val.Campos)
		p.Title = "Datos inválidos"
		problem.Write(w, r, p)
	case errors.As(err, &pet):
		problem.Write(w, r, problem.BadRequest(string(pet)))
	case errors.Is(err, dominio.ErrNoEncontrado):
		problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
	case errors.Is(err, dominio.ErrRolNoPermitido):
		problem.Write(w, r, problem.Forbidden("No puede asignar ni gestionar roles de mayor privilegio que los suyos."))
	case errors.Is(err, dominio.ErrDuplicado):
		problem.Write(w, r, problem.New(http.StatusConflict, "El email ya es usuario de esta empresa."))
	case errors.Is(err, dominio.ErrVersion):
		problem.Write(w, r, problem.New(http.StatusPreconditionFailed,
			"El recurso cambió desde que lo leyó (If-Match): vuelva a cargarlo."))
	case errors.Is(err, aplicacion.ErrIdentidad):
		// Nada quedó guardado (la tx se deshizo): reintentar es seguro.
		slog.WarnContext(r.Context(), "IdP no disponible", slog.Any("error", err))
		w.Header().Set("Retry-After", "5")
		problem.Write(w, r, problem.New(http.StatusServiceUnavailable,
			"El proveedor de identidad no está disponible; no se guardó el cambio. Intente de nuevo."))
	case errors.As(err, &prob):
		problem.Write(w, r, prob)
	default:
		problem.Write(w, r, problem.Internal(err))
	}
}
