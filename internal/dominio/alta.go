package dominio

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

// Alta de empresa por orgctl (H-ORG-02, design §6.1).

// Pasos de altas_empresa, en orden. Cada paso registra que lo anterior ya
// está hecho; la reanudación sigue desde el siguiente.
const (
	PasoDatos      = "DATOS"      // empresa + datos sembrados + eventos (una tx)
	PasoOrgIdP     = "ORG_IDP"    // organización en el IdP (kc_org_id guardado)
	PasoGrupos     = "GRUPOS"     // grupos rol-* de la organización
	PasoDuenoIdP   = "DUENO_IDP"  // dueño en el IdP: usuario, membresía, rol-empresa-owner
	PasoInvitado   = "INVITACION" // correo de invitación enviado (dueño nuevo)
	PasoCompleta   = "COMPLETA"   // usuarios_empresa del dueño + evento
	AltaEnCurso    = "EN_CURSO"
	AltaCompletada = "COMPLETA"
)

var ordenPasos = map[string]int{PasoDatos: 1, PasoOrgIdP: 2, PasoGrupos: 3, PasoDuenoIdP: 4, PasoInvitado: 5, PasoCompleta: 6}

// PasoHecho informa si el avance ya cubre el paso p.
func PasoHecho(avance, p string) bool { return ordenPasos[avance] >= ordenPasos[p] }

// Datos sembrados (H-ORG-02 pasos 4 a 6).
const (
	NombreEstablecimientoPrincipal            = "Principal"
	CodigoEstablecimientoPrincipal            = "PRINCIPAL"
	TributoIGV                                = "IGV"
	NombreTasaIGV                             = "IGV 18 %"
	PorcentajeIGV                  Porcentaje = 1800 // ADR-013
)

// SerieInicial: serie que Ventas crea al consumir EmpresaRegistrada
// (ADR-009 punto 8; contrato SerieInicial).
type SerieInicial struct {
	Tipo              string    `json:"tipo"`
	Serie             string    `json:"serie"`
	EstablecimientoID uuid.UUID `json:"establecimientoId"`
}

// SeriesIniciales: P-ORG-02 (R234): factura F001, boleta B001, notas de
// crédito FC01 (de facturas) y BC01 (de boletas) y nota de venta NV01, todas
// del establecimiento principal (0000).
func SeriesIniciales(principal uuid.UUID) []SerieInicial {
	return []SerieInicial{
		{Tipo: "01", Serie: "F001", EstablecimientoID: principal},
		{Tipo: "03", Serie: "B001", EstablecimientoID: principal},
		{Tipo: "07", Serie: "FC01", EstablecimientoID: principal},
		{Tipo: "07", Serie: "BC01", EstablecimientoID: principal},
		{Tipo: "NV", Serie: "NV01", EstablecimientoID: principal},
	}
}

// SolicitudAlta: datos de orgctl empresa crear.
type SolicitudAlta struct {
	RUC             string
	RazonSocial     string
	NombreComercial *string
	DireccionFiscal string
	Ubigeo          string
	Telefono        *string
	Email           *string
	Dueno           DuenoAlta
}

// DuenoAlta: el dueño que se invita con empresa-owner (H-ORG-02 paso 7).
type DuenoAlta struct {
	Email     string `json:"email"`
	Nombres   string `json:"nombres"`
	Apellidos string `json:"apellidos"`
}

// Normalizar recorta los textos y vacía los opcionales en blanco.
func (s SolicitudAlta) Normalizar() SolicitudAlta {
	s.RUC = Recortar(s.RUC)
	c := s.cambio().Normalizar()
	s.RazonSocial, s.NombreComercial, s.DireccionFiscal = c.RazonSocial, c.NombreComercial, c.DireccionFiscal
	s.Ubigeo, s.Telefono, s.Email = c.Ubigeo, c.Telefono, c.Email
	s.Dueno.Email = Recortar(s.Dueno.Email)
	s.Dueno.Nombres = Recortar(s.Dueno.Nombres)
	s.Dueno.Apellidos = Recortar(s.Dueno.Apellidos)
	return s
}

func (s SolicitudAlta) cambio() CambioEmpresa {
	return CambioEmpresa{RazonSocial: s.RazonSocial, NombreComercial: s.NombreComercial,
		DireccionFiscal: s.DireccionFiscal, Ubigeo: s.Ubigeo, Telefono: s.Telefono, Email: s.Email}
}

// Mensajes del RUC (libs-go/peru).
var mensajesRUC = []struct {
	err error
	msg string
}{
	{peru.ErrLongitud, "Debe tener 11 dígitos."},
	{peru.ErrNoNumerico, "Debe tener solo dígitos."},
	{peru.ErrPrefijoRUC, "Debe empezar con 10, 15, 17 o 20."},
	{peru.ErrDigitoVerificador, "El dígito verificador no es válido."},
}

// Validar revisa la solicitud (ya normalizada): RUC con libs-go/peru (H-ORG-02
// paso 1), datos de la empresa como PUT /empresa y datos del dueño. Que el
// ubigeo exista lo verifica el caso de uso. Campos con nombres de flag.
func (s SolicitudAlta) Validar() Errores {
	errs := s.cambio().Validar()
	if err := peru.ValidarRUC(s.RUC); err != nil {
		for _, m := range mensajesRUC {
			if errors.Is(err, m.err) {
				errs.Agregar("ruc", m.msg)
			}
		}
	}
	requerido(errs, "duenoEmail", s.Dueno.Email, 254)
	if s.Dueno.Email != "" && !emailValido(s.Dueno.Email) {
		errs.Agregar("duenoEmail", "No es un email válido.")
	}
	requerido(errs, "duenoNombres", s.Dueno.Nombres, 100)
	requerido(errs, "duenoApellidos", s.Dueno.Apellidos, 100)
	return errs
}

// SemillaAlta: todo lo que el paso DATOS guarda en una transacción.
type SemillaAlta struct {
	Empresa      Empresa
	Principal    Establecimiento
	TasaIGV      TasaImpuesto
	Modulos      Modulos
	Preferencias Preferencias
	Series       []SerieInicial
}

// NuevaSemilla arma la empresa ACTIVA (versión 1) y sus datos por defecto:
// establecimiento "Principal" 0000 (punto de venta y almacén, hereda el
// domicilio fiscal; ORG-R6), IGV 18 % predeterminado vigente desde hoy
// (ADR-013), todos los módulos (ADR-014) y las preferencias por defecto.
func NuevaSemilla(tid, principal, tasa uuid.UUID, hoy time.Time, s SolicitudAlta) SemillaAlta {
	emp := Empresa{
		ID: tid, RUC: s.RUC, RazonSocial: s.RazonSocial, NombreComercial: s.NombreComercial,
		DireccionFiscal: s.DireccionFiscal, Ubigeo: s.Ubigeo, Telefono: s.Telefono, Email: s.Email,
		Estado: EmpresaActiva, Version: 1, VersionTasas: 1, VersionModulos: 1,
	}
	est := NuevoEstablecimiento(principal, DatosEstablecimiento{
		Nombre: NombreEstablecimientoPrincipal, Codigo: CodigoEstablecimientoPrincipal, CodigoSunat: CodigoDomicilioFiscal,
		EsPuntoVenta: true, EsAlmacen: true, HeredaDomicilioFiscal: true,
	}, emp)
	igv := NuevaTasa(tasa, DatosTasa{
		CodigoTributo: TributoIGV, Nombre: NombreTasaIGV, VigenteDesde: hoy, Predeterminada: true,
	}, PorcentajeIGV)
	todos := EstadoModulos{Inventario: true, Caja: true, Compras: true, Promociones: true, FacturacionElectronica: true}
	return SemillaAlta{
		Empresa: emp, Principal: est, TasaIGV: igv,
		Modulos:      Modulos{EstadoModulos: todos, Version: 1},
		Preferencias: PreferenciasPredeterminadas(),
		Series:       SeriesIniciales(principal),
	}
}

// NuevoDueno arma el perfil del dueño (empresa-owner, todos los
// establecimientos) con su sub del IdP y el estado (INVITADO, o ACTIVO si ya
// completó una invitación en otra empresa, R58).
func NuevoDueno(id string, d DuenoAlta, estado string) UsuarioEmpresa {
	return UsuarioEmpresa{
		ID: id, Email: d.Email, Nombres: d.Nombres, Apellidos: d.Apellidos,
		Roles: []string{RolOwner}, Establecimientos: Asignacion{Todos: true}, Estado: estado, Version: 1,
	}
}
