package dominio

// Catálogos de referencia (H-ORG-09): ubigeo INEI y roles asignables.

// Departamento del ubigeo INEI.
type Departamento struct {
	Codigo string
	Nombre string
}

// Provincia del ubigeo INEI, con su departamento.
type Provincia struct {
	Codigo       string
	Nombre       string
	Departamento Departamento
}

// Distrito del ubigeo INEI (Ubigeo = código de 6 dígitos), con su provincia.
type Distrito struct {
	Ubigeo    string
	Nombre    string
	Provincia Provincia
}

// Rol asignable en una empresa, con su texto para la pantalla de usuarios
// (rolesAsignables, que reemplaza a tipousers; R185).
type Rol struct {
	Codigo      string
	Nombre      string
	Descripcion string
}

// textosRol: nombre y descripción de cada rol de empresa (02-identidad
// requirements §5.1; textos propuestos en T8).
var textosRol = map[string][2]string{
	RolOwner:           {"Propietario", "Control total de la empresa: configuración, usuarios y todos los módulos."},
	RolAdmin:           {"Administrador", "Configura la empresa y gestiona usuarios, salvo propietarios."},
	RolVendedor:        {"Vendedor", "Registra ventas y cotizaciones; consulta clientes, productos y precios."},
	RolCajero:          {"Cajero", "Opera la caja: apertura, cobros, egresos y cierre; también vende."},
	RolAlmacenero:      {"Almacenero", "Gestiona el inventario y las compras: entradas, salidas, traslados y ajustes."},
	RolReportesLectura: {"Reportes (lectura)", "Consulta reportes y ventas sin modificar datos."},
}

// RolesConTexto devuelve los roles asignables por un actor con esos roles
// (IDN-R4), de mayor a menor privilegio, con nombre y descripción.
func RolesConTexto(actor []string) []Rol {
	codigos := RolesAsignables(actor)
	out := make([]Rol, 0, len(codigos))
	for _, c := range codigos {
		t := textosRol[c]
		out = append(out, Rol{Codigo: c, Nombre: t[0], Descripcion: t[1]})
	}
	return out
}
