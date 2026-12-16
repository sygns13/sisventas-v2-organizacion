package dominio

import "slices"

// Módulos de la empresa (ADR-014; CHECK de modulos_empresa).
const (
	ModuloInventario             = "INVENTARIO"
	ModuloCaja                   = "CAJA"
	ModuloCompras                = "COMPRAS"
	ModuloPromociones            = "PROMOCIONES"
	ModuloFacturacionElectronica = "FACTURACION_ELECTRONICA"
)

// EstadoModulos: qué módulos están habilitados (ModulosDatos del contrato).
type EstadoModulos struct {
	Inventario, Caja, Compras, Promociones, FacturacionElectronica bool
}

// Mapa: código de módulo → habilitado (filas de modulos_empresa).
func (e EstadoModulos) Mapa() map[string]bool {
	return map[string]bool{
		ModuloInventario: e.Inventario, ModuloCaja: e.Caja, ModuloCompras: e.Compras,
		ModuloPromociones: e.Promociones, ModuloFacturacionElectronica: e.FacturacionElectronica,
	}
}

// EstadoDeMapa es el inverso de Mapa; un módulo ausente está deshabilitado.
func EstadoDeMapa(m map[string]bool) EstadoModulos {
	return EstadoModulos{
		Inventario: m[ModuloInventario], Caja: m[ModuloCaja], Compras: m[ModuloCompras],
		Promociones: m[ModuloPromociones], FacturacionElectronica: m[ModuloFacturacionElectronica],
	}
}

// Modulos: estado completo y su versión por tenant (empresas.version_modulos,
// R191).
type Modulos struct {
	EstadoModulos
	Version int
}

// Aplicar reemplaza el estado (H-ORG-05). Sin diferencias no sube la versión
// (cambio = false). requiereAjusteInicial es true si INVENTARIO pasa de
// apagado a encendido (ADR-014).
func (m Modulos) Aplicar(e EstadoModulos) (n Modulos, cambio, requiereAjusteInicial bool) {
	if m.EstadoModulos == e {
		return m, false, false
	}
	return Modulos{EstadoModulos: e, Version: m.Version + 1}, true, !m.Inventario && e.Inventario
}

// Valores de las preferencias tipadas (H-ORG-06; CHECK de preferencias_empresa).
var (
	FormatosImpresion = []string{"TICKET_80MM", "A4"}
	Monedas           = []string{"PEN"} // USD: P-REG-18, P-SUN-19
)

// DatosPreferencias: PreferenciasDatos del contrato.
type DatosPreferencias struct {
	ImpresionCopias      int
	ImpresionVistaPrevia bool
	ImpresionFormato     string
	MfaObligatorioAdmins bool
	MonedaPredeterminada string
}

// Validar revisa cada clave según su tipo (L8).
func (d DatosPreferencias) Validar() Errores {
	errs := Errores{}
	if d.ImpresionCopias < 0 || d.ImpresionCopias > 5 {
		errs.Agregar("impresionCopias", "Debe estar entre 0 y 5.")
	}
	if !slices.Contains(FormatosImpresion, d.ImpresionFormato) {
		errs.Agregar("impresionFormato", "Debe ser TICKET_80MM o A4.")
	}
	if !slices.Contains(Monedas, d.MonedaPredeterminada) {
		errs.Agregar("monedaPredeterminada", "Debe ser PEN.")
	}
	return errs
}

// Preferencias de la empresa con su versión (ETag).
type Preferencias struct {
	DatosPreferencias
	Version int
}

// PreferenciasPredeterminadas: los DEFAULT de preferencias_empresa (si orgctl
// no creó la fila).
func PreferenciasPredeterminadas() Preferencias {
	return Preferencias{DatosPreferencias: DatosPreferencias{
		ImpresionCopias: 1, ImpresionVistaPrevia: true, ImpresionFormato: "TICKET_80MM",
		MfaObligatorioAdmins: true, MonedaPredeterminada: "PEN",
	}, Version: 1}
}

// Aplicar reemplaza las preferencias. Sin diferencias no sube la versión
// (cambio = false); cambioMfa avisa que hay que recalcular mfa_requerido en
// el IdP (R48, R54).
func (p Preferencias) Aplicar(d DatosPreferencias) (n Preferencias, cambio, cambioMfa bool) {
	if p.DatosPreferencias == d {
		return p, false, false
	}
	return Preferencias{DatosPreferencias: d, Version: p.Version + 1}, true,
		p.MfaObligatorioAdmins != d.MfaObligatorioAdmins
}
