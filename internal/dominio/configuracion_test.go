package dominio_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func f(y int, m time.Month, d int) time.Time { return dominio.Fecha(y, m, d) }

func TestHoyLima(t *testing.T) {
	// 2026-12-16 03:00 UTC = 2026-12-15 22:00 en Lima (UTC-5).
	if got := dominio.HoyLima(time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)); !got.Equal(f(2026, 12, 15)) {
		t.Fatalf("hoy %v", got)
	}
	if got := dominio.HoyLima(time.Date(2026, 12, 16, 5, 0, 0, 0, time.UTC)); !got.Equal(f(2026, 12, 16)) {
		t.Fatalf("hoy %v", got)
	}
	if _, err := dominio.ParseFecha("2026-02-30"); err == nil {
		t.Fatal("fecha inexistente aceptada")
	}
}

// L7: 0 < p < 100 con 2 decimales. T1 escenario 7: IGV 150 → rechazado.
func TestPorcentaje(t *testing.T) {
	for s, want := range map[string]dominio.Porcentaje{"18.00": 1800, "10.50": 1050, "0.01": 1, "99.99": 9999, "8.00": 800} {
		p, ok := dominio.ParsePorcentaje(s)
		if !ok || p != want || p.String() != s {
			t.Errorf("%s → %d %v (%s)", s, p, ok, p.String())
		}
	}
	for _, s := range []string{"150.00", "150", "100.00", "0.00", "18", "18.5", "18.000", "-1.00", "018.00", " 18.00", "1e1", ""} {
		if _, ok := dominio.ParsePorcentaje(s); ok {
			t.Errorf("%q aceptado", s)
		}
	}
}

func datosTasa() dominio.DatosTasa {
	return dominio.DatosTasa{CodigoTributo: " IGV ", Nombre: " IGV 18 % ", Porcentaje: "18.00",
		VigenteDesde: f(2027, 1, 1), Predeterminada: true}
}

func TestDatosTasa_Validar(t *testing.T) {
	d := datosTasa().Normalizar()
	p, errs := d.Validar()
	if len(errs) != 0 || p != 1800 || d.CodigoTributo != "IGV" || d.Nombre != "IGV 18 %" {
		t.Fatalf("%v %d %+v", errs, p, d)
	}
	d = dominio.DatosTasa{CodigoTributo: "IGVXXXXXXXX", Porcentaje: "150.00", VigenteDesde: f(2027, 1, 1),
		VigenteHasta: new(f(2026, 12, 31))}
	if _, errs := d.Validar(); !slices.Equal(campos(errs), []string{"codigoTributo", "nombre", "porcentaje", "vigenteHasta"}) {
		t.Fatalf("%v", errs)
	}
	d = datosTasa()
	d.VigenteHasta = new(f(2027, 1, 1)) // un solo día: válido
	if _, errs := d.Validar(); len(errs) != 0 {
		t.Fatalf("%v", errs)
	}
}

func tasa(nombre string, pred bool, desde time.Time, hasta *time.Time) dominio.TasaImpuesto {
	return dominio.TasaImpuesto{ID: uuid.New(), CodigoTributo: "IGV", Nombre: nombre, Porcentaje: 1800,
		VigenteDesde: desde, VigenteHasta: hasta, Predeterminada: pred, Version: 1}
}

// H-ORG-04: sin solape por tributo y nombre; una predeterminada por tributo y fecha.
func TestValidarVigencias(t *testing.T) {
	igv18 := tasa("IGV 18 %", true, f(2020, 1, 1), new(f(2026, 12, 31)))
	especial := tasa("IGV 10,5 %", false, f(2026, 1, 1), new(f(2026, 12, 31)))
	todas := []dominio.TasaImpuesto{igv18, especial}

	for nombre, c := range map[string]struct {
		t    dominio.TasaImpuesto
		want error
	}{
		"mismo nombre, se superpone un día":     {tasa("IGV 18 %", false, f(2026, 12, 31), nil), dominio.ErrSolapeVigencia},
		"mismo nombre, contiguo":                {tasa("IGV 18 %", true, f(2027, 1, 1), nil), nil},
		"mismo nombre, dentro":                  {tasa("IGV 18 %", false, f(2021, 1, 1), new(f(2021, 2, 1))), dominio.ErrSolapeVigencia},
		"otro nombre, no predeterminada":        {tasa("IGV 15 %", false, f(2026, 6, 1), nil), nil},
		"otra predeterminada que se superpone":  {tasa("IGV 15 %", true, f(2026, 6, 1), nil), dominio.ErrPredeterminadaDuplicada},
		"predeterminada antes de todas":         {tasa("IGV 19 %", true, f(2010, 1, 1), new(f(2019, 12, 31))), nil},
		"otro tributo, mismo nombre y fechas":   {func() dominio.TasaImpuesto { x := igv18; x.ID = uuid.New(); x.CodigoTributo = "IVAP"; return x }(), nil},
		"la misma tasa (modificación) no choca": {igv18, nil},
	} {
		t.Run(nombre, func(t *testing.T) {
			if err := dominio.ValidarVigencias(c.t, todas); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
				t.Fatalf("%v, se esperaba %v", err, c.want)
			}
		})
	}
	// Dos sin fin del mismo nombre siempre chocan.
	if err := dominio.ValidarVigencias(tasa("X", false, f(2030, 1, 1), nil), []dominio.TasaImpuesto{tasa("X", false, f(2031, 1, 1), nil)}); !errors.Is(err, dominio.ErrSolapeVigencia) {
		t.Fatal(err)
	}
}

// ORG-R4: una tasa vigente o pasada no se modifica.
func TestTasa_Modificar(t *testing.T) {
	hoy := f(2026, 12, 15)
	futura := tasa("IGV 15 %", false, f(2027, 1, 1), nil)
	d := datosTasa().Normalizar()
	n, err := futura.Modificar(d, 1800, hoy)
	if err != nil || n.Version != 2 || n.ID != futura.ID || n.Nombre != "IGV 18 %" || !n.Predeterminada {
		t.Fatalf("%v %+v", err, n)
	}
	for _, desde := range []time.Time{hoy, f(2020, 1, 1)} {
		vigente := tasa("IGV 18 %", true, desde, nil)
		if _, err := vigente.Modificar(d, 1800, hoy); err == nil {
			t.Fatalf("desde %v: se modificó una tasa vigente", desde)
		}
	}
}

func TestTasa_CerrarVigencia(t *testing.T) {
	hoy := f(2026, 12, 15)
	vigente := tasa("IGV 18 %", true, f(2020, 1, 1), nil)

	n, cambio, err := vigente.CerrarVigencia(hoy, hoy)
	if err != nil || !cambio || !n.VigenteHasta.Equal(hoy) || n.Version != 2 || vigente.VigenteHasta != nil {
		t.Fatalf("hoy: %v %v %+v", err, cambio, n)
	}
	if _, _, err := vigente.CerrarVigencia(f(2026, 12, 14), hoy); err == nil {
		t.Fatal("cierre anterior a hoy aceptado")
	}
	futura := tasa("IGV 15 %", false, f(2027, 1, 1), nil)
	if _, _, err := futura.CerrarVigencia(f(2026, 12, 31), hoy); err == nil {
		t.Fatal("cierre anterior al inicio aceptado")
	}
	if n, cambio, err := futura.CerrarVigencia(f(2027, 1, 1), hoy); err != nil || !cambio || n.Version != 2 {
		t.Fatalf("cierre el mismo día del inicio: %v", err)
	}
	// Ya terminó: no se toca (ORG-R4), ni para reabrirla.
	pasada := tasa("IGV 19 %", false, f(2010, 1, 1), new(f(2019, 12, 31)))
	if _, _, err := pasada.CerrarVigencia(f(2030, 1, 1), hoy); err == nil {
		t.Fatal("se reabrió una tasa pasada")
	}
	// Misma fecha: sin cambio.
	cerrada := tasa("IGV 18 %", true, f(2020, 1, 1), new(f(2026, 12, 31)))
	if n, cambio, err := cerrada.CerrarVigencia(f(2026, 12, 31), hoy); err != nil || cambio || n.Version != 1 {
		t.Fatalf("misma fecha: %v %v %+v", err, cambio, n)
	}
	// Termina hoy: todavía se puede mover (no terminó).
	terminaHoy := tasa("IGV 18 %", true, f(2020, 1, 1), new(hoy))
	if _, cambio, err := terminaHoy.CerrarVigencia(f(2027, 1, 1), hoy); err != nil || !cambio {
		t.Fatalf("termina hoy: %v", err)
	}
}

// ADR-014: requiereAjusteInicial solo al reactivar INVENTARIO.
func TestModulos_Aplicar(t *testing.T) {
	todos := dominio.EstadoModulos{Inventario: true, Caja: true, Compras: true, Promociones: true, FacturacionElectronica: true}
	m := dominio.Modulos{EstadoModulos: todos, Version: 3}
	if n, cambio, ajuste := m.Aplicar(todos); cambio || ajuste || n.Version != 3 {
		t.Fatalf("sin cambio: %v %v %+v", cambio, ajuste, n)
	}
	sinInv := todos
	sinInv.Inventario = false
	n, cambio, ajuste := m.Aplicar(sinInv)
	if !cambio || ajuste || n.Version != 4 || n.Inventario {
		t.Fatalf("apagar inventario: %v %v %+v", cambio, ajuste, n)
	}
	if n2, cambio, ajuste := n.Aplicar(todos); !cambio || !ajuste || n2.Version != 5 {
		t.Fatalf("reactivar inventario: %v %v %+v", cambio, ajuste, n2)
	}
	sinCaja := sinInv
	sinCaja.Caja = false
	if _, _, ajuste := n.Aplicar(sinCaja); ajuste {
		t.Fatal("otro módulo no requiere ajuste")
	}
	if got := dominio.EstadoDeMapa(todos.Mapa()); got != todos || len(todos.Mapa()) != 5 {
		t.Fatalf("mapa: %+v", got)
	}
	if got := dominio.EstadoDeMapa(map[string]bool{dominio.ModuloCaja: true}); got != (dominio.EstadoModulos{Caja: true}) {
		t.Fatalf("ausente = deshabilitado: %+v", got)
	}
}

func TestPreferencias(t *testing.T) {
	p := dominio.PreferenciasPredeterminadas()
	if p.Version != 1 || p.ImpresionCopias != 1 || !p.MfaObligatorioAdmins || p.MonedaPredeterminada != "PEN" {
		t.Fatalf("predeterminadas %+v", p)
	}
	if errs := p.Validar(); len(errs) != 0 {
		t.Fatalf("%v", errs)
	}
	malas := dominio.DatosPreferencias{ImpresionCopias: 6, ImpresionFormato: "A5", MonedaPredeterminada: "USD"}
	if errs := malas.Validar(); !slices.Equal(campos(errs), []string{"impresionCopias", "impresionFormato", "monedaPredeterminada"}) {
		t.Fatalf("%v", errs)
	}
	malas = p.DatosPreferencias
	malas.ImpresionCopias = -1
	if errs := malas.Validar(); errs["impresionCopias"] == nil {
		t.Fatalf("%v", errs)
	}

	if n, cambio, mfa := p.Aplicar(p.DatosPreferencias); cambio || mfa || n.Version != 1 {
		t.Fatal("sin cambio")
	}
	d := p.DatosPreferencias
	d.ImpresionCopias = 2
	if n, cambio, mfa := p.Aplicar(d); !cambio || mfa || n.Version != 2 {
		t.Fatal("copias")
	}
	d.MfaObligatorioAdmins = false
	if n, cambio, mfa := p.Aplicar(d); !cambio || !mfa || n.Version != 2 || n.MfaObligatorioAdmins {
		t.Fatal("mfa")
	}
}
