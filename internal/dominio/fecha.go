package dominio

import (
	"time"
	_ "time/tzdata" // America/Lima también en la imagen distroless
)

// FormatoFecha: fechas de negocio en el contrato (format: date).
const FormatoFecha = time.DateOnly

var lima = mustLoad("America/Lima")

func mustLoad(nombre string) *time.Location {
	loc, err := time.LoadLocation(nombre)
	if err != nil {
		panic(err)
	}
	return loc
}

// Fecha devuelve la fecha civil (00:00 UTC) de y, m, d. Las fechas de
// negocio se comparan sin hora ni zona.
func Fecha(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// HoyLima es la fecha de negocio del instante t en America/Lima (ADR-012).
func HoyLima(t time.Time) time.Time {
	y, m, d := t.In(lima).Date()
	return Fecha(y, m, d)
}

// HoraLima es el instante t en America/Lima (horaServidor del subgrafo,
// ADR-012).
func HoraLima(t time.Time) time.Time { return t.In(lima) }

// ParseFecha lee AAAA-MM-DD.
func ParseFecha(s string) (time.Time, error) { return time.Parse(FormatoFecha, s) }
