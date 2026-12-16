package dominio_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

var dni = &dominio.TipoDocumento{Codigo: "1", LongitudMin: new(8), LongitudMax: new(8), SoloDigitos: true}

func datosOK() dominio.UsuarioNuevo {
	return dominio.UsuarioNuevo{Email: "ana@empresa.pe", DatosUsuario: dominio.DatosUsuario{
		Nombres: "Ana", Apellidos: "Pérez", TipoDocumento: new("1"), NumeroDocumento: new("40000000"),
		Roles: []string{dominio.RolVendedor},
	}}
}

func TestRolesAsignables_IDNR4(t *testing.T) {
	casos := map[string]struct {
		actor []string
		want  []string
	}{
		"owner":           {[]string{dominio.RolOwner}, dominio.RolesEmpresa},
		"admin":           {[]string{dominio.RolAdmin, dominio.RolCajero}, dominio.RolesEmpresa[1:]},
		"vendedor":        {[]string{dominio.RolVendedor}, nil},
		"platform-admin":  {[]string{dominio.RolPlataforma}, nil},
		"owner con admin": {[]string{dominio.RolAdmin, dominio.RolOwner}, dominio.RolesEmpresa},
	}
	for nombre, c := range casos {
		if got := dominio.RolesAsignables(c.actor); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, se esperaba %v", nombre, got, c.want)
		}
	}
	for _, c := range []struct {
		actor, roles []string
		ok           bool
	}{
		{[]string{dominio.RolAdmin}, []string{dominio.RolVendedor, dominio.RolAdmin}, true},
		{[]string{dominio.RolAdmin}, []string{dominio.RolOwner}, false},
		{[]string{dominio.RolOwner}, []string{dominio.RolOwner}, true},
		{[]string{dominio.RolOwner}, []string{dominio.RolPlataforma}, false},
	} {
		err := dominio.ValidarRolesAsignables(c.actor, c.roles)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, dominio.ErrRolNoPermitido)) {
			t.Errorf("%v asigna %v: %v", c.actor, c.roles, err)
		}
	}
}

func TestUsuarioNuevo_Validar(t *testing.T) {
	if errs := datosOK().Validar(dni); len(errs) != 0 {
		t.Fatalf("datos válidos: %v", errs)
	}
	largo := strings.Repeat("x", 101)
	casos := map[string]struct {
		f     func(*dominio.UsuarioNuevo)
		td    *dominio.TipoDocumento
		campo string
	}{
		"email vacío":      {func(n *dominio.UsuarioNuevo) { n.Email = "" }, dni, "email"},
		"email con nombre": {func(n *dominio.UsuarioNuevo) { n.Email = "Ana <ana@x.pe>" }, dni, "email"},
		"email largo":      {func(n *dominio.UsuarioNuevo) { n.Email = strings.Repeat("a", 250) + "@x.pe" }, dni, "email"},
		"nombres largos":   {func(n *dominio.UsuarioNuevo) { n.Nombres = largo }, dni, "nombres"},
		"apellidos vacíos": {func(n *dominio.UsuarioNuevo) { n.Apellidos = "" }, dni, "apellidos"},
		"teléfono largo":   {func(n *dominio.UsuarioNuevo) { n.Telefono = new(strings.Repeat("9", 31)) }, dni, "telefono"},
		"DNI con letras":   {func(n *dominio.UsuarioNuevo) { n.NumeroDocumento = new("4000000A") }, dni, "numeroDocumento"},
		"DNI de 9":         {func(n *dominio.UsuarioNuevo) { n.NumeroDocumento = new("400000001") }, dni, "numeroDocumento"},
		"número largo":     {func(n *dominio.UsuarioNuevo) { n.NumeroDocumento = new(strings.Repeat("1", 21)) }, dni, "numeroDocumento"},
		"tipo sin número":  {func(n *dominio.UsuarioNuevo) { n.NumeroDocumento = nil }, dni, "numeroDocumento"},
		"número sin tipo":  {func(n *dominio.UsuarioNuevo) { n.TipoDocumento = nil }, nil, "tipoDocumento"},
		"tipo inexistente": {func(*dominio.UsuarioNuevo) {}, nil, "tipoDocumento"},
		"roles repetidos":  {func(n *dominio.UsuarioNuevo) { n.Roles = []string{"cajero", "cajero"} }, dni, "roles"},
		"rol mal formado":  {func(n *dominio.UsuarioNuevo) { n.Roles = []string{"Cajero"} }, dni, "roles"},
		"ids repetidos":    {func(n *dominio.UsuarioNuevo) { id := uuid.New(); n.Establecimientos.IDs = []uuid.UUID{id, id} }, dni, "establecimientos"},
		"todos e ids": {func(n *dominio.UsuarioNuevo) {
			n.Establecimientos = dominio.Asignacion{Todos: true, IDs: []uuid.UUID{uuid.New()}}
		}, dni, "establecimientos"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			n := datosOK()
			c.f(&n)
			if errs := n.Normalizar().Validar(c.td); errs[c.campo] == nil {
				t.Fatalf("falta errors[%s]: %v", c.campo, errs)
			}
		})
	}
	// platform-admin no es error de datos (lo rechaza IDN-R4 con 403).
	n := datosOK()
	n.Roles = []string{dominio.RolPlataforma}
	if errs := n.Validar(dni); errs["roles"] != nil {
		t.Fatalf("platform-admin: %v", errs)
	}
	// Documento opcional; sin tipo ni número es válido.
	n = datosOK()
	n.TipoDocumento, n.NumeroDocumento = nil, nil
	if errs := n.Validar(nil); len(errs) != 0 {
		t.Fatalf("sin documento: %v", errs)
	}
	// Carnet de extranjería: sin mínimo, alfanumérico.
	n = datosOK()
	n.TipoDocumento, n.NumeroDocumento = new("4"), new("AB12")
	if errs := n.Validar(&dominio.TipoDocumento{Codigo: "4", LongitudMax: new(12)}); len(errs) != 0 {
		t.Fatalf("CE: %v", errs)
	}
}

func TestUsuarioNuevo_Normalizar(t *testing.T) {
	n := dominio.UsuarioNuevo{Email: "  Ana@Empresa.PE ", DatosUsuario: dominio.DatosUsuario{
		Nombres: " Ana ", TipoDocumento: new(" "), Telefono: new(" 999 "),
	}}.Normalizar()
	if n.Email != "ana@empresa.pe" || n.Nombres != "Ana" || n.TipoDocumento != nil || *n.Telefono != "999" {
		t.Fatalf("%+v", n)
	}
}

func TestUsuarioEmpresa_Ciclo(t *testing.T) {
	id1, id2 := uuid.MustParse("01938f00-0000-7000-8000-000000000002"), uuid.MustParse("01938f00-0000-7000-8000-000000000001")
	n := datosOK()
	n.Roles = []string{dominio.RolCajero, dominio.RolOwner}
	n.Establecimientos.IDs = []uuid.UUID{id1, id2}
	u := dominio.NuevoUsuario("op-1", n)
	if u.ID != "op-1" || u.Estado != dominio.EstadoPendienteIdP || u.Version != 1 || u.Visible() ||
		!slices.Equal(u.Roles, []string{dominio.RolOwner, dominio.RolCajero}) || u.Establecimientos.IDs[0] != id2 {
		t.Fatalf("%+v", u)
	}
	u.Estado = dominio.EstadoInvitado
	if !u.Visible() || !u.OwnerActivo() {
		t.Fatal("un owner INVITADO cuenta como activo (ORG-R5)")
	}
	m := u.Modificar(dominio.DatosUsuario{Nombres: "B", Apellidos: "C", Roles: []string{dominio.RolAdmin}})
	if m.Version != 2 || m.OwnerActivo() || m.Establecimientos.IDs == nil {
		t.Fatalf("%+v", m)
	}
	if err := dominio.ValidarUltimoOwner(u, m, 1, "roles"); err == nil {
		t.Fatal("último owner")
	}
	if err := dominio.ValidarUltimoOwner(u, m, 2, "roles"); err != nil {
		t.Fatal(err)
	}
	i, cambio := u.ConEstado(dominio.EstadoInactivo)
	if !cambio || i.Version != 2 || i.OwnerActivo() {
		t.Fatalf("%+v", i)
	}
	if _, cambio := i.ConEstado(dominio.EstadoInactivo); cambio {
		t.Fatal("sin cambio no sube la versión")
	}
	f := u
	f.Estado = dominio.EstadoFallido
	if f.Visible() {
		t.Fatal("FALLIDO no es visible")
	}
}

func TestDiferenciaRoles(t *testing.T) {
	agregar, quitar := dominio.DiferenciaRoles([]string{"vendedor", "cajero"}, []string{"cajero", "empresa-admin"})
	if !slices.Equal(agregar, []string{"empresa-admin"}) || !slices.Equal(quitar, []string{"vendedor"}) {
		t.Fatalf("%v %v", agregar, quitar)
	}
	if !dominio.EsAdministrador([]string{"empresa-owner"}) || dominio.EsAdministrador([]string{"cajero"}) {
		t.Fatal("EsAdministrador")
	}
	if got := dominio.OrdenarRoles([]string{"reportes-lectura", "x", "empresa-owner"}); !slices.Equal(got,
		[]string{"empresa-owner", "reportes-lectura", "x"}) {
		t.Fatalf("%v", got)
	}
}
