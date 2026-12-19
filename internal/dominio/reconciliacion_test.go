package dominio_test

import (
	"slices"
	"testing"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func usuarioConciliable(estado string, roles ...string) dominio.UsuarioEmpresa {
	return dominio.UsuarioEmpresa{
		ID: "0193a1c0-0000-7000-8000-000000000001", Email: "ana@empresa.pe", Nombres: "Ana", Apellidos: "Pérez",
		Roles: roles, Estado: estado, Version: 3,
	}
}

func TestConciliar(t *testing.T) {
	casos := []struct {
		nombre  string
		u       dominio.UsuarioEmpresa
		m       dominio.EstadoMiembro
		cambios []string
		estado  string
		roles   []string
		email   string
	}{
		{
			nombre: "sin diferencias",
			u:      usuarioConciliable(dominio.EstadoActivo, dominio.RolVendedor, dominio.RolCajero),
			m: dominio.EstadoMiembro{Email: "ANA@empresa.pe", Habilitado: true,
				Roles: []string{dominio.RolCajero, dominio.RolVendedor}},
			estado: dominio.EstadoActivo, roles: []string{dominio.RolVendedor, dominio.RolCajero}, email: "ana@empresa.pe",
		},
		{
			nombre:  "rol cambiado a mano en el IdP",
			u:       usuarioConciliable(dominio.EstadoActivo, dominio.RolVendedor),
			m:       dominio.EstadoMiembro{Email: "ana@empresa.pe", Habilitado: true, Roles: []string{dominio.RolCajero, dominio.RolAdmin}},
			cambios: []string{dominio.CampoRoles},
			estado:  dominio.EstadoActivo, roles: []string{dominio.RolAdmin, dominio.RolCajero}, email: "ana@empresa.pe",
		},
		{
			nombre:  "sin grupos en el IdP: sin roles",
			u:       usuarioConciliable(dominio.EstadoActivo, dominio.RolVendedor),
			m:       dominio.EstadoMiembro{Email: "ana@empresa.pe", Habilitado: true},
			cambios: []string{dominio.CampoRoles},
			estado:  dominio.EstadoActivo, roles: []string{}, email: "ana@empresa.pe",
		},
		{
			nombre:  "invitación completada",
			u:       usuarioConciliable(dominio.EstadoInvitado, dominio.RolVendedor),
			m:       dominio.EstadoMiembro{Email: "ana@empresa.pe", Habilitado: true, Roles: []string{dominio.RolVendedor}},
			cambios: []string{dominio.CampoEstado},
			estado:  dominio.EstadoActivo, roles: []string{dominio.RolVendedor}, email: "ana@empresa.pe",
		},
		{
			nombre: "invitación pendiente",
			u:      usuarioConciliable(dominio.EstadoInvitado, dominio.RolVendedor),
			m:      dominio.EstadoMiembro{Email: "ana@empresa.pe", Habilitado: true, Pendiente: true, Roles: []string{dominio.RolVendedor}},
			estado: dominio.EstadoInvitado, roles: []string{dominio.RolVendedor}, email: "ana@empresa.pe",
		},
		{
			nombre:  "deshabilitado en el IdP: INACTIVO con sus roles",
			u:       usuarioConciliable(dominio.EstadoActivo, dominio.RolVendedor),
			m:       dominio.EstadoMiembro{Email: "ana@empresa.pe", Roles: []string{dominio.RolCajero}},
			cambios: []string{dominio.CampoEstado},
			estado:  dominio.EstadoInactivo, roles: []string{dominio.RolVendedor}, email: "ana@empresa.pe",
		},
		{
			nombre: "INACTIVO habilitado y sin grupos (otra empresa): sin cambios",
			u:      usuarioConciliable(dominio.EstadoInactivo, dominio.RolVendedor),
			m:      dominio.EstadoMiembro{Email: "ana@empresa.pe", Habilitado: true},
			estado: dominio.EstadoInactivo, roles: []string{dominio.RolVendedor}, email: "ana@empresa.pe",
		},
		{
			nombre:  "email cambiado en el IdP",
			u:       usuarioConciliable(dominio.EstadoInactivo, dominio.RolVendedor),
			m:       dominio.EstadoMiembro{Email: "Ana.Perez@empresa.pe"},
			cambios: []string{dominio.CampoEmail},
			estado:  dominio.EstadoInactivo, roles: []string{dominio.RolVendedor}, email: "ana.perez@empresa.pe",
		},
		{
			nombre: "alta en curso: no se concilia",
			u:      usuarioConciliable(dominio.EstadoPendienteIdP, dominio.RolVendedor),
			m:      dominio.EstadoMiembro{Email: "otro@empresa.pe", Habilitado: true},
			estado: dominio.EstadoPendienteIdP, roles: []string{dominio.RolVendedor}, email: "ana@empresa.pe",
		},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			n, cambios := c.u.Conciliar(c.m)
			if !slices.Equal(cambios, c.cambios) {
				t.Fatalf("cambios %v, se esperaba %v", cambios, c.cambios)
			}
			if n.Estado != c.estado || n.Email != c.email || !slices.Equal(n.Roles, c.roles) && len(n.Roles)+len(c.roles) > 0 {
				t.Fatalf("estado %s, email %s, roles %v", n.Estado, n.Email, n.Roles)
			}
			version := c.u.Version
			if len(c.cambios) > 0 {
				version++
			}
			if n.Version != version {
				t.Fatalf("versión %d, se esperaba %d", n.Version, version)
			}
		})
	}
}

func TestRolesConocidos(t *testing.T) {
	ok, no := dominio.RolesConocidos([]string{dominio.RolCajero, "platform-admin", dominio.RolOwner, "x"})
	if !slices.Equal(ok, []string{dominio.RolOwner, dominio.RolCajero}) || !slices.Equal(no, []string{"platform-admin", "x"}) {
		t.Fatalf("conocidos %v, desconocidos %v", ok, no)
	}
}
