package dominio

import (
	"github.com/google/uuid"
)

// Estados de la empresa.
const (
	EmpresaActiva     = "ACTIVA"
	EmpresaSuspendida = "SUSPENDIDA"
)

// Empresa es el tenant (H-ORG-01). El RUC no cambia por la API (ORG-R2).
type Empresa struct {
	ID              uuid.UUID // = tenant_id
	RUC             string
	RazonSocial     string
	NombreComercial *string
	DireccionFiscal string
	Ubigeo          string
	Telefono        *string
	Email           *string
	Estado          string
	Version         int
	// Versiones por tenant de los agregados de tasas y de módulos
	// (aggregateversion de sus eventos; R191). No las cambia PUT /empresa.
	VersionTasas   int
	VersionModulos int
}

// CambioEmpresa son los campos que el usuario puede modificar (PUT
// /empresa). El logo se omite por ahora (R186, P-ORG-05).
type CambioEmpresa struct {
	RazonSocial     string
	NombreComercial *string
	DireccionFiscal string
	Ubigeo          string
	Telefono        *string
	Email           *string
}

// Normalizar recorta los textos y vacía los opcionales en blanco.
func (c CambioEmpresa) Normalizar() CambioEmpresa {
	c.RazonSocial = Recortar(c.RazonSocial)
	c.NombreComercial = RecortarOpcional(c.NombreComercial)
	c.DireccionFiscal = Recortar(c.DireccionFiscal)
	c.Ubigeo = Recortar(c.Ubigeo)
	c.Telefono = RecortarOpcional(c.Telefono)
	c.Email = RecortarOpcional(c.Email)
	return c
}

// Validar revisa formato y longitudes (ya normalizado). Que el ubigeo
// exista en el catálogo lo verifica el caso de uso.
func (c CambioEmpresa) Validar() Errores {
	errs := Errores{}
	requerido(errs, "razonSocial", c.RazonSocial, 200)
	opcional(errs, "nombreComercial", c.NombreComercial, 200)
	requerido(errs, "direccionFiscal", c.DireccionFiscal, 300)
	ubigeoValido(errs, "ubigeo", c.Ubigeo)
	opcional(errs, "telefono", c.Telefono, 30)
	if c.Email != nil {
		opcional(errs, "email", c.Email, 254)
		if !emailValido(*c.Email) {
			errs.Agregar("email", "No es un email válido.")
		}
	}
	return errs
}

// Aplicar devuelve la empresa con el cambio y la versión siguiente, e
// informa si cambió el domicilio fiscal (dirección o ubigeo; ORG-R6).
func (e Empresa) Aplicar(c CambioEmpresa) (nueva Empresa, cambioDomicilio bool) {
	nueva = e
	nueva.RazonSocial = c.RazonSocial
	nueva.NombreComercial = c.NombreComercial
	nueva.DireccionFiscal = c.DireccionFiscal
	nueva.Ubigeo = c.Ubigeo
	nueva.Telefono = c.Telefono
	nueva.Email = c.Email
	nueva.Version = e.Version + 1
	return nueva, nueva.DireccionFiscal != e.DireccionFiscal || nueva.Ubigeo != e.Ubigeo
}
