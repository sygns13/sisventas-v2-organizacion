package dominio

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Roles (02-identidad requirements §5.1). Los de empresa son roles del
// cliente sisventas-api, asignados por empresa con los grupos rol-<rol> de
// la organización (R54); platform-admin es de realm y nadie de empresa lo
// asigna (IDN-R4).
const (
	RolPlataforma      = "platform-admin"
	RolOwner           = "empresa-owner"
	RolAdmin           = "empresa-admin"
	RolVendedor        = "vendedor"
	RolCajero          = "cajero"
	RolAlmacenero      = "almacenero"
	RolReportesLectura = "reportes-lectura"
)

// RolesEmpresa: roles asignables en una empresa, de mayor a menor privilegio.
var RolesEmpresa = []string{RolOwner, RolAdmin, RolVendedor, RolCajero, RolAlmacenero, RolReportesLectura}

// Estados del usuario en la empresa (design §2, §6.2).
const (
	EstadoPendienteIdP = "PENDIENTE_IDP" // alta en curso: aún no existe en el IdP
	EstadoInvitado     = "INVITADO"      // creado; no completó la invitación
	EstadoActivo       = "ACTIVO"
	EstadoInactivo     = "INACTIVO"
	EstadoFallido      = "FALLIDO" // alta compensada (no ocupa el email ni el documento)
)

// ErrRolNoPermitido: el actor intenta asignar (o gestionar a un usuario con)
// un rol de mayor privilegio que el suyo, o platform-admin (IDN-R4). HTTP 403.
var ErrRolNoPermitido = errors.New("rol no permitido para el actor")

// ErrDuplicado: el recurso ya existe (HTTP 409); p. ej. el email ya es
// usuario de esta empresa.
var ErrDuplicado = errors.New("ya existe")

// RolesAsignables devuelve los roles que puede asignar un actor con los roles
// dados (IDN-R4): empresa-owner, todos los de empresa; empresa-admin, todos
// menos empresa-owner (requirements §5.1); el resto, ninguno.
func RolesAsignables(actor []string) []string {
	switch {
	case slices.Contains(actor, RolOwner):
		return slices.Clone(RolesEmpresa)
	case slices.Contains(actor, RolAdmin):
		return slices.Clone(RolesEmpresa[1:])
	}
	return nil
}

// ValidarRolesAsignables: todos los roles deben estar entre los asignables
// por el actor. Se aplica a los roles pedidos y a los actuales del usuario
// destino (un admin no gestiona a un owner).
func ValidarRolesAsignables(actor, roles []string) error {
	permitidos := RolesAsignables(actor)
	for _, r := range roles {
		if !slices.Contains(permitidos, r) {
			return ErrRolNoPermitido
		}
	}
	return nil
}

// EsAdministrador: owner o admin (los que exigen MFA si la empresa lo pide).
func EsAdministrador(roles []string) bool {
	return slices.Contains(roles, RolOwner) || slices.Contains(roles, RolAdmin)
}

// DiferenciaRoles: roles a agregar y a quitar para pasar de antes a despues.
func DiferenciaRoles(antes, despues []string) (agregar, quitar []string) {
	for _, r := range despues {
		if !slices.Contains(antes, r) {
			agregar = append(agregar, r)
		}
	}
	for _, r := range antes {
		if !slices.Contains(despues, r) {
			quitar = append(quitar, r)
		}
	}
	return agregar, quitar
}

// TipoDocumento: fila del catálogo SUNAT 06 (tipos_documento_identidad).
type TipoDocumento struct {
	Codigo      string
	Abreviatura string
	Descripcion string
	LongitudMin *int
	LongitudMax *int
	SoloDigitos bool
}

// Asignacion de establecimientos (IDN-R6): todos, o una selección del tenant.
type Asignacion struct {
	Todos bool
	IDs   []uuid.UUID
}

// DatosUsuario: lo que el actor envía en el alta y la modificación
// (UsuarioCambio del contrato). El email solo va en el alta.
type DatosUsuario struct {
	Nombres          string
	Apellidos        string
	TipoDocumento    *string
	NumeroDocumento  *string
	Telefono         *string
	Roles            []string
	Establecimientos Asignacion
}

// UsuarioNuevo: UsuarioNuevo del contrato (sin contraseña: la fija el
// usuario desde la invitación).
type UsuarioNuevo struct {
	Email string
	DatosUsuario
}

var reRol = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Normalizar recorta los textos y convierte "" en nil.
func (d DatosUsuario) Normalizar() DatosUsuario {
	d.Nombres = Recortar(d.Nombres)
	d.Apellidos = Recortar(d.Apellidos)
	d.TipoDocumento = RecortarOpcional(d.TipoDocumento)
	d.NumeroDocumento = RecortarOpcional(d.NumeroDocumento)
	d.Telefono = RecortarOpcional(d.Telefono)
	d.Roles = slices.Clone(d.Roles)
	d.Establecimientos.IDs = slices.Clone(d.Establecimientos.IDs)
	return d
}

// Normalizar recorta y pasa el email a minúsculas (único en el realm sin
// distinguir mayúsculas, IDN-R5).
func (n UsuarioNuevo) Normalizar() UsuarioNuevo {
	n.Email = strings.ToLower(Recortar(n.Email))
	n.DatosUsuario = n.DatosUsuario.Normalizar()
	return n
}

// Validar revisa el alta: email y datos.
func (n UsuarioNuevo) Validar(td *TipoDocumento) Errores {
	errs := n.DatosUsuario.Validar(td)
	switch {
	case n.Email == "":
		errs.Agregar("email", "Es obligatorio.")
	case utf8.RuneCountInString(n.Email) > 254 || !emailValido(n.Email):
		errs.Agregar("email", "No es un email válido.")
	}
	return errs
}

// Validar revisa los datos (ya normalizados). td es el tipo de documento
// del catálogo (nil si no se envió o no existe). Que los roles no superen
// los del actor (IDN-R4, 403) y que los establecimientos sean del tenant lo
// verifica el caso de uso.
func (d DatosUsuario) Validar(td *TipoDocumento) Errores {
	errs := Errores{}
	requerido(errs, "nombres", d.Nombres, 100)
	requerido(errs, "apellidos", d.Apellidos, 100)
	opcional(errs, "telefono", d.Telefono, 30)
	validarDocumento(errs, d.TipoDocumento, d.NumeroDocumento, td)
	validarRoles(errs, d.Roles)
	a := d.Establecimientos
	switch {
	case a.Todos && len(a.IDs) > 0:
		errs.Agregar("establecimientos", "Con todos = true, la lista de establecimientos debe ir vacía.")
	case hayRepetidos(a.IDs):
		errs.Agregar("establecimientos", "Hay establecimientos repetidos.")
	}
	return errs
}

func validarDocumento(errs Errores, tipo, numero *string, td *TipoDocumento) {
	switch {
	case tipo == nil && numero == nil:
		return
	case tipo == nil:
		errs.Agregar("tipoDocumento", "Es obligatorio si se envía el número de documento.")
		return
	case td == nil:
		errs.Agregar("tipoDocumento", "No existe en el catálogo de tipos de documento.")
		return
	case numero == nil:
		errs.Agregar("numeroDocumento", "Es obligatorio si se envía el tipo de documento.")
		return
	}
	n := utf8.RuneCountInString(*numero)
	switch {
	case n > 20:
		errs.Agregar("numeroDocumento", "Supera el máximo de caracteres.")
	case td.SoloDigitos && !soloDigitos(*numero):
		errs.Agregar("numeroDocumento", "Debe tener solo dígitos.")
	case td.LongitudMin != nil && n < *td.LongitudMin, td.LongitudMax != nil && n > *td.LongitudMax:
		errs.Agregar("numeroDocumento", "No tiene la longitud del tipo de documento.")
	}
}

// validarRoles: al menos uno, sin repetir y conocidos. platform-admin no es
// un error de datos: lo rechaza IDN-R4 con 403.
func validarRoles(errs Errores, roles []string) {
	if len(roles) == 0 {
		errs.Agregar("roles", "Debe tener al menos un rol.")
		return
	}
	if hayRepetidos(roles) {
		errs.Agregar("roles", "Hay roles repetidos.")
	}
	for _, r := range roles {
		if !reRol.MatchString(r) || (!slices.Contains(RolesEmpresa, r) && r != RolPlataforma) {
			errs.Agregar("roles", "Rol desconocido: "+r+".")
		}
	}
}

func hayRepetidos[T comparable](v []T) bool {
	vistos := make(map[T]bool, len(v))
	for _, x := range v {
		if vistos[x] {
			return true
		}
		vistos[x] = true
	}
	return false
}

func soloDigitos(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// UsuarioEmpresa: perfil del usuario en un tenant (usuarios_empresa); la
// identidad (email, credenciales) es del IdP. ID es el sub del IdP (o el
// id de la operación mientras está PENDIENTE_IDP, design §6.2).
type UsuarioEmpresa struct {
	ID               string
	Email            string
	Nombres          string
	Apellidos        string
	TipoDocumento    *string
	NumeroDocumento  *string
	Telefono         *string
	Roles            []string
	Establecimientos Asignacion
	Estado           string
	Version          int
}

// NuevoUsuario arma el alta PENDIENTE_IDP, versión 1, con el id de la
// operación (atributo creado_por_op en el IdP).
func NuevoUsuario(op string, n UsuarioNuevo) UsuarioEmpresa {
	u := UsuarioEmpresa{ID: op, Email: n.Email, Estado: EstadoPendienteIdP, Version: 1}.conDatos(n.DatosUsuario)
	return u
}

// Modificar aplica los datos y sube la versión.
func (u UsuarioEmpresa) Modificar(d DatosUsuario) UsuarioEmpresa {
	n := u.conDatos(d)
	n.Version = u.Version + 1
	return n
}

func (u UsuarioEmpresa) conDatos(d DatosUsuario) UsuarioEmpresa {
	u.Nombres, u.Apellidos = d.Nombres, d.Apellidos
	u.TipoDocumento, u.NumeroDocumento, u.Telefono = d.TipoDocumento, d.NumeroDocumento, d.Telefono
	u.Roles = OrdenarRoles(d.Roles)
	u.Establecimientos = Asignacion{Todos: d.Establecimientos.Todos, IDs: ordenarIDs(d.Establecimientos.IDs)}
	return u
}

// ConEstado cambia el estado; sin cambio no sube la versión.
func (u UsuarioEmpresa) ConEstado(estado string) (UsuarioEmpresa, bool) {
	if u.Estado == estado {
		return u, false
	}
	u.Estado = estado
	u.Version++
	return u, true
}

// Visible: el usuario existe para la API (las altas en curso o compensadas
// no: 404).
func (u UsuarioEmpresa) Visible() bool {
	return u.Estado != EstadoPendienteIdP && u.Estado != EstadoFallido
}

// OwnerActivo: cuenta para ORG-R5 (INVITADO también: es el dueño en camino).
func (u UsuarioEmpresa) OwnerActivo() bool {
	return slices.Contains(u.Roles, RolOwner) && (u.Estado == EstadoInvitado || u.Estado == EstadoActivo)
}

// ValidarUltimoOwner impide que el cambio antes → despues deje a la empresa
// sin empresa-owner activo (ORG-R5). activos: owners activos antes del
// cambio (incluido este).
func ValidarUltimoOwner(antes, despues UsuarioEmpresa, activos int, campo string) error {
	if antes.OwnerActivo() && !despues.OwnerActivo() && activos <= 1 {
		return Validacion(campo, "Es el último empresa-owner activo de la empresa.")
	}
	return nil
}

// OrdenarRoles: en el orden de RolesEmpresa (estable para eventos y
// comparaciones).
func OrdenarRoles(roles []string) []string {
	out := slices.Clone(roles)
	slices.SortStableFunc(out, func(a, b string) int { return indiceRol(a) - indiceRol(b) })
	return out
}

func indiceRol(r string) int {
	if i := slices.Index(RolesEmpresa, r); i >= 0 {
		return i
	}
	return len(RolesEmpresa)
}

func ordenarIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	if out == nil {
		out = []uuid.UUID{}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}
