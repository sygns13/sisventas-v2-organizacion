package dominio

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Errores de las restricciones de tasas; el caso de uso los traduce al campo
// del comando (vigenteDesde en el alta, vigenteHasta al cerrar). También los
// devuelve el adaptador pg cuando la restricción EXCLUDE de la BD (segunda
// barrera) rechaza el cambio.
var (
	ErrSolapeVigencia          = errors.New("vigencia superpuesta con otra tasa del mismo tributo y nombre")
	ErrPredeterminadaDuplicada = errors.New("otra tasa predeterminada del mismo tributo en esas fechas")
)

// Mensajes de las reglas de vigencia (H-ORG-04).
const (
	MsgSolapeVigencia          = "Se superpone con la vigencia de otra tasa del mismo tributo y nombre."
	MsgPredeterminadaDuplicada = "Ya hay otra tasa predeterminada de este tributo en esas fechas."
)

// Porcentaje en centésimas (18,00 % = 1800): sin flotantes (ADR-013).
type Porcentaje int64

// Mismo patrón que el contrato: 2 decimales, 0 < p < 100 (L7).
var rePorcentaje = regexp.MustCompile(`^([1-9][0-9]?\.[0-9]{2}|0\.(0[1-9]|[1-9][0-9]))$`)

// ParsePorcentaje lee "18.00". Falso si no tiene 2 decimales o está fuera
// de 0 < p < 100.
func ParsePorcentaje(s string) (Porcentaje, bool) {
	if !rePorcentaje.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.Replace(s, ".", "", 1), 10, 64)
	return Porcentaje(n), err == nil
}

// String: decimal con 2 decimales ("18.00"), como el contrato.
func (p Porcentaje) String() string { return fmt.Sprintf("%d.%02d", p/100, p%100) }

// TasaImpuesto (H-ORG-04). Las ventas copian la tasa aplicada (ADR-013):
// una tasa vigente o pasada no se edita (ORG-R4).
type TasaImpuesto struct {
	ID             uuid.UUID
	CodigoTributo  string
	Nombre         string
	Porcentaje     Porcentaje
	VigenteDesde   time.Time
	VigenteHasta   *time.Time // nil = sin fin
	Predeterminada bool
	Version        int
}

// DatosTasa: TasaImpuestoDatos del contrato. El porcentaje llega como texto
// y lo valida el dominio (L7).
type DatosTasa struct {
	CodigoTributo  string
	Nombre         string
	Porcentaje     string
	VigenteDesde   time.Time
	VigenteHasta   *time.Time
	Predeterminada bool
}

// Normalizar recorta los textos.
func (d DatosTasa) Normalizar() DatosTasa {
	d.CodigoTributo = Recortar(d.CodigoTributo)
	d.Nombre = Recortar(d.Nombre)
	d.Porcentaje = Recortar(d.Porcentaje)
	return d
}

// Validar revisa los datos (ya normalizados) y devuelve el porcentaje.
func (d DatosTasa) Validar() (Porcentaje, Errores) {
	errs := Errores{}
	requerido(errs, "codigoTributo", d.CodigoTributo, 10)
	requerido(errs, "nombre", d.Nombre, 100)
	p, ok := ParsePorcentaje(d.Porcentaje)
	if !ok {
		errs.Agregar("porcentaje", "Debe ser mayor que 0 y menor que 100, con 2 decimales (p. ej. \"18.00\").")
	}
	if d.VigenteHasta != nil && d.VigenteHasta.Before(d.VigenteDesde) {
		errs.Agregar("vigenteHasta", "No puede ser anterior al inicio de la vigencia.")
	}
	return p, errs
}

// NuevaTasa arma una tasa versión 1 con datos ya validados.
func NuevaTasa(id uuid.UUID, d DatosTasa, p Porcentaje) TasaImpuesto {
	return TasaImpuesto{ID: id, Version: 1}.conDatos(d, p)
}

func (t TasaImpuesto) conDatos(d DatosTasa, p Porcentaje) TasaImpuesto {
	t.CodigoTributo, t.Nombre, t.Porcentaje = d.CodigoTributo, d.Nombre, p
	t.VigenteDesde, t.VigenteHasta, t.Predeterminada = d.VigenteDesde, d.VigenteHasta, d.Predeterminada
	return t
}

// VigenteEn: la fecha d está en [VigenteDesde, VigenteHasta] (hasta abierto
// si es nil).
func (t TasaImpuesto) VigenteEn(d time.Time) bool {
	return !t.VigenteDesde.After(d) && (t.VigenteHasta == nil || !t.VigenteHasta.Before(d))
}

// YaVigente: la tasa entró en vigencia (o ya terminó) en la fecha hoy.
func (t TasaImpuesto) YaVigente(hoy time.Time) bool { return !t.VigenteDesde.After(hoy) }

// Modificar aplica PUT a una tasa que aún no entra en vigencia (ORG-R4).
func (t TasaImpuesto) Modificar(d DatosTasa, p Porcentaje, hoy time.Time) (TasaImpuesto, error) {
	if t.YaVigente(hoy) {
		return t, Validacion("vigenteDesde",
			"La tasa ya entró en vigencia: no se modifica. Cierre su vigencia y registre otra.")
	}
	n := t.conDatos(d, p)
	n.Version = t.Version + 1
	return n, nil
}

// CerrarVigencia fija vigente_hasta. La fecha no puede ser anterior al
// inicio de la vigencia ni a hoy (decisión de T5), y una tasa cuya vigencia
// ya terminó no se toca (ORG-R4). La misma fecha que ya tiene no es un
// cambio (cambio = false).
func (t TasaImpuesto) CerrarVigencia(hasta, hoy time.Time) (n TasaImpuesto, cambio bool, err error) {
	switch {
	case t.VigenteHasta != nil && t.VigenteHasta.Before(hoy):
		return t, false, Validacion("vigenteHasta", "La vigencia de la tasa ya terminó.")
	case hasta.Before(t.VigenteDesde):
		return t, false, Validacion("vigenteHasta", "No puede ser anterior al inicio de la vigencia.")
	case hasta.Before(hoy):
		return t, false, Validacion("vigenteHasta", "No puede ser anterior a hoy.")
	case t.VigenteHasta != nil && t.VigenteHasta.Equal(hasta):
		return t, false, nil
	}
	n = t
	n.VigenteHasta = &hasta
	n.Version = t.Version + 1
	return n, true, nil
}

// se superponen los rangos cerrados [desde, hasta] (hasta nil = sin fin).
func (t TasaImpuesto) solapa(o TasaImpuesto) bool {
	finT := t.VigenteHasta == nil || !t.VigenteHasta.Before(o.VigenteDesde)
	finO := o.VigenteHasta == nil || !o.VigenteHasta.Before(t.VigenteDesde)
	return finT && finO
}

// ValidarVigencias revisa t contra las demás tasas del tenant (H-ORG-04):
// sin solape para el mismo tributo y nombre, y una sola predeterminada por
// tributo en cada fecha. Devuelve ErrSolapeVigencia o
// ErrPredeterminadaDuplicada (la BD aplica las mismas reglas con EXCLUDE).
func ValidarVigencias(t TasaImpuesto, todas []TasaImpuesto) error {
	var errPred error
	for _, o := range todas {
		if o.ID == t.ID || o.CodigoTributo != t.CodigoTributo || !t.solapa(o) {
			continue
		}
		if o.Nombre == t.Nombre {
			return ErrSolapeVigencia
		}
		if t.Predeterminada && o.Predeterminada {
			errPred = ErrPredeterminadaDuplicada
		}
	}
	return errPred
}
