package aplicacion

import (
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Tipos de evento (contratos/eventos/organizacion, design §5).
const (
	TipoEmpresaActualizada         = "pe.sisventas.organizacion.EmpresaActualizada.v1"
	TipoEstablecimientoActualizado = "pe.sisventas.organizacion.EstablecimientoActualizado.v1"
	TipoTasasImpuestoActualizadas  = "pe.sisventas.organizacion.TasasImpuestoActualizadas.v1"
	TipoModulosEmpresaActualizados = "pe.sisventas.organizacion.ModulosEmpresaActualizados.v1"
	TipoConfiguracionActualizada   = "pe.sisventas.organizacion.ConfiguracionEmpresaActualizada.v1"
)

// Acciones y entidades de la auditoría (ORG-R8).
const (
	AccionCrear                = "CREAR"
	AccionModificar            = "MODIFICAR"
	AccionActivar              = "ACTIVAR"
	AccionDesactivar           = "DESACTIVAR"
	AccionSincronizarDomicilio = "SINCRONIZAR_DOMICILIO"
	AccionCerrarVigencia       = "CERRAR_VIGENCIA"
	EntidadEmpresa             = "empresa"
	EntidadEstablecimiento     = "establecimiento"
	EntidadTasaImpuesto        = "tasa_impuesto"
	EntidadModulos             = "modulos"
	EntidadPreferencias        = "preferencias"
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

// TasaImpuestoVista es la tasa en la respuesta REST, el evento y la
// auditoría (TasaImpuesto de contratos): porcentaje como decimal en texto
// (ADR-013) y fechas AAAA-MM-DD.
type TasaImpuestoVista struct {
	ID             uuid.UUID `json:"id"`
	CodigoTributo  string    `json:"codigoTributo"`
	Nombre         string    `json:"nombre"`
	Porcentaje     string    `json:"porcentaje"`
	VigenteDesde   string    `json:"vigenteDesde"`
	VigenteHasta   *string   `json:"vigenteHasta"`
	Predeterminada bool      `json:"predeterminada"`
	Version        int       `json:"version"`
}

// VistaTasa convierte la entidad.
func VistaTasa(t dominio.TasaImpuesto) TasaImpuestoVista {
	v := TasaImpuestoVista{
		ID: t.ID, CodigoTributo: t.CodigoTributo, Nombre: t.Nombre, Porcentaje: t.Porcentaje.String(),
		VigenteDesde: t.VigenteDesde.Format(dominio.FormatoFecha), Predeterminada: t.Predeterminada, Version: t.Version,
	}
	if t.VigenteHasta != nil {
		v.VigenteHasta = new(t.VigenteHasta.Format(dominio.FormatoFecha))
	}
	return v
}

// TasasVista: data de TasasImpuestoActualizadas (todas las tasas del tenant).
type TasasVista struct {
	Tasas []TasaImpuestoVista `json:"tasas"`
}

// VistaTasas convierte la lista.
func VistaTasas(ts []dominio.TasaImpuesto) TasasVista {
	v := TasasVista{Tasas: make([]TasaImpuestoVista, 0, len(ts))}
	for _, t := range ts {
		v.Tasas = append(v.Tasas, VistaTasa(t))
	}
	return v
}

// ModulosVista: ModulosEmpresa de contratos.
type ModulosVista struct {
	Inventario             bool `json:"inventario"`
	Caja                   bool `json:"caja"`
	Compras                bool `json:"compras"`
	Promociones            bool `json:"promociones"`
	FacturacionElectronica bool `json:"facturacionElectronica"`
	Version                int  `json:"version"`
}

// VistaModulos convierte el estado.
func VistaModulos(m dominio.Modulos) ModulosVista {
	return ModulosVista{
		Inventario: m.Inventario, Caja: m.Caja, Compras: m.Compras, Promociones: m.Promociones,
		FacturacionElectronica: m.FacturacionElectronica, Version: m.Version,
	}
}

// ModulosEventoVista: data de ModulosEmpresaActualizados.
type ModulosEventoVista struct {
	Modulos               ModulosVista `json:"modulos"`
	RequiereAjusteInicial bool         `json:"requiereAjusteInicial"`
}

// PreferenciasVista: PreferenciasEmpresa de contratos (respuesta, evento y
// auditoría).
type PreferenciasVista struct {
	ImpresionCopias      int    `json:"impresionCopias"`
	ImpresionVistaPrevia bool   `json:"impresionVistaPrevia"`
	ImpresionFormato     string `json:"impresionFormato"`
	MfaObligatorioAdmins bool   `json:"mfaObligatorioAdmins"`
	MonedaPredeterminada string `json:"monedaPredeterminada"`
	Version              int    `json:"version"`
}

// VistaPreferencias convierte las preferencias.
func VistaPreferencias(p dominio.Preferencias) PreferenciasVista {
	return PreferenciasVista{
		ImpresionCopias: p.ImpresionCopias, ImpresionVistaPrevia: p.ImpresionVistaPrevia,
		ImpresionFormato: p.ImpresionFormato, MfaObligatorioAdmins: p.MfaObligatorioAdmins,
		MonedaPredeterminada: p.MonedaPredeterminada, Version: p.Version,
	}
}
