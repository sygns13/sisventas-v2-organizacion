package dominio

import (
	"slices"
	"strings"
)

// Reconciliación de usuarios_empresa con el IdP (design §6.4): el IdP es la
// fuente de verdad de la identidad, la membresía y los roles por empresa
// (R54); usuarios_empresa guarda una copia de roles, estado y email.

// Campos que la reconciliación corrige (y tipos de diferencia de la métrica
// organizacion_reconciliacion_diferencias).
const (
	CampoRoles  = "roles"
	CampoEstado = "estado"
	CampoEmail  = "email"
)

// MiembroIdP: un miembro de la organización del tenant en el IdP. Roles: los
// de sus grupos rol-<rol> en esa organización.
type MiembroIdP struct {
	ID         string
	Email      string
	Habilitado bool
	Roles      []string
}

// EstadoMiembro: lo que la reconciliación compara de un miembro. Pendiente:
// no completó la invitación (solo se consulta para los INVITADO
// habilitados; en el resto no se usa).
type EstadoMiembro struct {
	Email      string
	Habilitado bool
	Pendiente  bool
	Roles      []string
}

// RolesConocidos separa los roles de empresa (RolesEmpresa) de los que no lo
// son (grupos rol-* que no corresponden a ningún rol asignable: se reportan).
func RolesConocidos(roles []string) (conocidos, desconocidos []string) {
	for _, r := range roles {
		if slices.Contains(RolesEmpresa, r) {
			conocidos = append(conocidos, r)
		} else {
			desconocidos = append(desconocidos, r)
		}
	}
	return OrdenarRoles(conocidos), desconocidos
}

// Conciliar aplica al usuario lo que dice el IdP y devuelve los campos
// corregidos (vacío: sin cambios, misma versión). Reglas (T7):
//
//   - email distinto (sin distinguir mayúsculas) → el del IdP;
//   - INACTIVO: nada más. Desactivar quita sus grupos en esta empresa pero
//     lo deja habilitado si tiene otras (T6): ni los roles ni enabled del
//     IdP dicen nada de su estado aquí;
//   - INVITADO o ACTIVO deshabilitado en el IdP → INACTIVO (conserva los
//     roles guardados: activar los devuelve);
//   - INVITADO o ACTIVO habilitado: roles = los del IdP; INVITADO que ya
//     completó la invitación → ACTIVO.
//
// Los demás estados (PENDIENTE_IDP, FALLIDO) no se concilian.
func (u UsuarioEmpresa) Conciliar(m EstadoMiembro) (UsuarioEmpresa, []string) {
	if u.Estado != EstadoInvitado && u.Estado != EstadoActivo && u.Estado != EstadoInactivo {
		return u, nil
	}
	n := u
	var cambios []string
	if m.Email != "" && !strings.EqualFold(m.Email, u.Email) {
		n.Email = strings.ToLower(m.Email)
		cambios = append(cambios, CampoEmail)
	}
	switch {
	case u.Estado == EstadoInactivo:
	case !m.Habilitado:
		n.Estado = EstadoInactivo
		cambios = append(cambios, CampoEstado)
	default:
		if roles := OrdenarRoles(m.Roles); !slices.Equal(roles, OrdenarRoles(u.Roles)) {
			n.Roles = roles
			cambios = append(cambios, CampoRoles)
		}
		if u.Estado == EstadoInvitado && !m.Pendiente {
			n.Estado = EstadoActivo
			cambios = append(cambios, CampoEstado)
		}
	}
	if len(cambios) > 0 {
		n.Version = u.Version + 1
	}
	return n, cambios
}
