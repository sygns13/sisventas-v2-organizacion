package aplicacion

import (
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Tipos de evento (contratos/eventos/organizacion, design §5).
const (
	TipoEmpresaActualizada         = "pe.sisventas.organizacion.EmpresaActualizada.v1"
	TipoEstablecimientoActualizado = "pe.sisventas.organizacion.EstablecimientoActualizado.v1"
)

// Acciones y entidades de la auditoría (ORG-R8).
const (
	AccionCrear                = "CREAR"
	AccionModificar            = "MODIFICAR"
	AccionActivar              = "ACTIVAR"
	AccionDesactivar           = "DESACTIVAR"
	AccionSincronizarDomicilio = "SINCRONIZAR_DOMICILIO"
	EntidadEmpresa             = "empresa"
	EntidadEstablecimiento     = "establecimiento"
)

// Mensajes de unicidad (L3); el adaptador pg los usa también cuando el
// índice único de la BD (segunda barrera) rechaza una carrera.
const (
	MsgNombreDuplicado      = "Ya existe un establecimiento con ese nombre."
	MsgCodigoDuplicado      = "Ya existe un establecimiento con ese código."
	MsgCodigoSunatDuplicado = "Ya existe un establecimiento con ese código SUNAT."
)

// EmpresaVista es la empresa en la respuesta REST, el evento y la
// auditoría (Empresa de contratos: openapi y _tipos/organizacion).
type EmpresaVista struct {
	ID              uuid.UUID `json:"id"`
	RUC             string    `json:"ruc"`
	RazonSocial     string    `json:"razonSocial"`
	NombreComercial *string   `json:"nombreComercial"`
	DireccionFiscal string    `json:"direccionFiscal"`
	Ubigeo          string    `json:"ubigeo"`
	Telefono        *string   `json:"telefono"`
	Email           *string   `json:"email"`
	Estado          string    `json:"estado"`
	Version         int       `json:"version"`
}

// VistaEmpresa convierte la entidad.
func VistaEmpresa(e dominio.Empresa) EmpresaVista {
	return EmpresaVista{
		ID: e.ID, RUC: e.RUC, RazonSocial: e.RazonSocial, NombreComercial: e.NombreComercial,
		DireccionFiscal: e.DireccionFiscal, Ubigeo: e.Ubigeo, Telefono: e.Telefono, Email: e.Email,
		Estado: e.Estado, Version: e.Version,
	}
}

// EstablecimientoVista es el establecimiento en la respuesta REST, el
// evento y la auditoría (Establecimiento de contratos).
type EstablecimientoVista struct {
	ID                    uuid.UUID `json:"id"`
	Nombre                string    `json:"nombre"`
	Codigo                string    `json:"codigo"`
	CodigoSunat           string    `json:"codigoSunat"`
	EsPuntoVenta          bool      `json:"esPuntoVenta"`
	EsAlmacen             bool      `json:"esAlmacen"`
	Direccion             string    `json:"direccion"`
	Ubigeo                string    `json:"ubigeo"`
	HeredaDomicilioFiscal bool      `json:"heredaDomicilioFiscal"`
	Activo                bool      `json:"activo"`
	Version               int       `json:"version"`
}

// VistaEstablecimiento convierte la entidad.
func VistaEstablecimiento(e dominio.Establecimiento) EstablecimientoVista {
	return EstablecimientoVista{
		ID: e.ID, Nombre: e.Nombre, Codigo: e.Codigo, CodigoSunat: e.CodigoSunat,
		EsPuntoVenta: e.EsPuntoVenta, EsAlmacen: e.EsAlmacen, Direccion: e.Direccion, Ubigeo: e.Ubigeo,
		HeredaDomicilioFiscal: e.HeredaDomicilioFiscal, Activo: e.Activo, Version: e.Version,
	}
}
