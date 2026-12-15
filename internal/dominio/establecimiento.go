package dominio

import (
	"github.com/google/uuid"
)

// CodigoDomicilioFiscal es el código SUNAT del establecimiento que
// representa el domicilio fiscal (ORG-R6). Lo crean orgctl (H-ORG-02) y la
// migración (R172); por la API no se asigna ni se quita.
const CodigoDomicilioFiscal = "0000"

// Establecimiento: local, sucursal o almacén de la empresa (H-ORG-03).
// Nunca se borra (ORG-R3): se desactiva.
type Establecimiento struct {
	ID                    uuid.UUID
	Nombre                string
	Codigo                string
	CodigoSunat           string
	EsPuntoVenta          bool
	EsAlmacen             bool
	Direccion             string
	Ubigeo                string
	HeredaDomicilioFiscal bool
	Activo                bool
	Version               int
}

// DatosEstablecimiento: lo que el usuario envía en el alta y la
// modificación (EstablecimientoDatos del contrato).
type DatosEstablecimiento struct {
	Nombre                string
	Codigo                string
	CodigoSunat           string
	EsPuntoVenta          bool
	EsAlmacen             bool
	Direccion             string
	Ubigeo                string
	HeredaDomicilioFiscal bool
}

// Normalizar recorta los textos.
func (d DatosEstablecimiento) Normalizar() DatosEstablecimiento {
	d.Nombre = Recortar(d.Nombre)
	d.Codigo = Recortar(d.Codigo)
	d.CodigoSunat = Recortar(d.CodigoSunat)
	d.Direccion = Recortar(d.Direccion)
	d.Ubigeo = Recortar(d.Ubigeo)
	return d
}

// Validar revisa los datos (ya normalizados). codigoActual es el código
// SUNAT guardado ("" en el alta): 0000 no se asigna ni se quita por la API.
// Si hereda el domicilio fiscal, la dirección y el ubigeo enviados se
// ignoran (se copian de la empresa) y no se validan. La unicidad y que el
// ubigeo exista los verifica el caso de uso.
func (d DatosEstablecimiento) Validar(codigoActual string) Errores {
	errs := Errores{}
	requerido(errs, "nombre", d.Nombre, 100)
	requerido(errs, "codigo", d.Codigo, 20)
	switch {
	case !reCodigoSunat.MatchString(d.CodigoSunat):
		errs.Agregar("codigoSunat", "Debe tener 4 dígitos.")
	case codigoActual == CodigoDomicilioFiscal && d.CodigoSunat != CodigoDomicilioFiscal:
		errs.Agregar("codigoSunat", "El código 0000 del domicilio fiscal no se puede cambiar.")
	case codigoActual != CodigoDomicilioFiscal && d.CodigoSunat == CodigoDomicilioFiscal:
		errs.Agregar("codigoSunat", "El código 0000 está reservado al domicilio fiscal.")
	}
	if !d.EsPuntoVenta && !d.EsAlmacen {
		errs.Agregar("esPuntoVenta", "Debe ser punto de venta, almacén o ambos.")
	}
	if d.HeredaDomicilioFiscal {
		if d.CodigoSunat != CodigoDomicilioFiscal {
			errs.Agregar("heredaDomicilioFiscal", "Solo el establecimiento 0000 hereda el domicilio fiscal.")
		}
	} else {
		requerido(errs, "direccion", d.Direccion, 300)
		ubigeoValido(errs, "ubigeo", d.Ubigeo)
	}
	return errs
}

// NuevoEstablecimiento arma un establecimiento activo, versión 1.
func NuevoEstablecimiento(id uuid.UUID, d DatosEstablecimiento, emp Empresa) Establecimiento {
	e := Establecimiento{ID: id, Activo: true}.conDatos(d, emp)
	e.Version = 1
	return e
}

// Modificar aplica los datos y sube la versión.
func (e Establecimiento) Modificar(d DatosEstablecimiento, emp Empresa) Establecimiento {
	n := e.conDatos(d, emp)
	n.Version = e.Version + 1
	return n
}

func (e Establecimiento) conDatos(d DatosEstablecimiento, emp Empresa) Establecimiento {
	e.Nombre = d.Nombre
	e.Codigo = d.Codigo
	e.CodigoSunat = d.CodigoSunat
	e.EsPuntoVenta = d.EsPuntoVenta
	e.EsAlmacen = d.EsAlmacen
	e.HeredaDomicilioFiscal = d.HeredaDomicilioFiscal
	if d.HeredaDomicilioFiscal {
		e.Direccion, e.Ubigeo = emp.DireccionFiscal, emp.Ubigeo
	} else {
		e.Direccion, e.Ubigeo = d.Direccion, d.Ubigeo
	}
	return e
}

// ConActivo cambia el estado; sin cambio (ya estaba así) no sube la versión.
func (e Establecimiento) ConActivo(activo bool) (Establecimiento, bool) {
	if e.Activo == activo {
		return e, false
	}
	e.Activo = activo
	e.Version++
	return e, true
}

// SincronizarDomicilio copia la dirección y el ubigeo de la empresa si el
// establecimiento hereda el domicilio fiscal y difieren (ORG-R6).
func (e Establecimiento) SincronizarDomicilio(emp Empresa) (Establecimiento, bool) {
	if !e.HeredaDomicilioFiscal || (e.Direccion == emp.DireccionFiscal && e.Ubigeo == emp.Ubigeo) {
		return e, false
	}
	e.Direccion, e.Ubigeo = emp.DireccionFiscal, emp.Ubigeo
	e.Version++
	return e, true
}

// PuntoVentaActivo: cuenta para ORG-R5.
func (e Establecimiento) PuntoVentaActivo() bool { return e.Activo && e.EsPuntoVenta }

// ValidarUltimoPuntoVenta impide que el cambio antes → despues deje a la
// empresa sin punto de venta activo (ORG-R5). activos es el número de
// puntos de venta activos antes del cambio (incluido este).
func ValidarUltimoPuntoVenta(antes, despues Establecimiento, activos int, campo string) error {
	if antes.PuntoVentaActivo() && !despues.PuntoVentaActivo() && activos <= 1 {
		return Validacion(campo, "Es el último punto de venta activo de la empresa.")
	}
	return nil
}
