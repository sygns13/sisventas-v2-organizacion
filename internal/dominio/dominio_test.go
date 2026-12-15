package dominio_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func campos(errs dominio.Errores) []string {
	var out []string
	for k := range errs {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func cambioValido() dominio.CambioEmpresa {
	return dominio.CambioEmpresa{
		RazonSocial: "Comercial Andina S.A.C.", NombreComercial: new("Andina"),
		DireccionFiscal: "Av. Luzuriaga 123", Ubigeo: "020101", Telefono: new("043421000"),
		Email: new("contacto@andina.pe"),
	}
}

// H-ORG-01: validación de los campos de la empresa.
func TestCambioEmpresa_Validar(t *testing.T) {
	casos := map[string]struct {
		mod  func(*dominio.CambioEmpresa)
		want []string
	}{
		"válido":                 {func(*dominio.CambioEmpresa) {}, nil},
		"opcionales nil":         {func(c *dominio.CambioEmpresa) { c.NombreComercial, c.Telefono, c.Email = nil, nil, nil }, nil},
		"razón social vacía":     {func(c *dominio.CambioEmpresa) { c.RazonSocial = "   " }, []string{"razonSocial"}},
		"razón social larga":     {func(c *dominio.CambioEmpresa) { c.RazonSocial = strings.Repeat("ñ", 201) }, []string{"razonSocial"}},
		"razón social 200 runas": {func(c *dominio.CambioEmpresa) { c.RazonSocial = strings.Repeat("ñ", 200) }, nil},
		"dirección vacía":        {func(c *dominio.CambioEmpresa) { c.DireccionFiscal = "" }, []string{"direccionFiscal"}},
		"ubigeo corto":           {func(c *dominio.CambioEmpresa) { c.Ubigeo = "02010" }, []string{"ubigeo"}},
		"ubigeo letras":          {func(c *dominio.CambioEmpresa) { c.Ubigeo = "02010A" }, []string{"ubigeo"}},
		"email inválido":         {func(c *dominio.CambioEmpresa) { c.Email = new("no-es-email") }, []string{"email"}},
		"email con nombre":       {func(c *dominio.CambioEmpresa) { c.Email = new("Ana <a@b.pe>") }, []string{"email"}},
		"teléfono largo":         {func(c *dominio.CambioEmpresa) { c.Telefono = new(strings.Repeat("9", 31)) }, []string{"telefono"}},
		"nombre comercial largo": {func(c *dominio.CambioEmpresa) { c.NombreComercial = new(strings.Repeat("x", 201)) }, []string{"nombreComercial"}},
		"varios":                 {func(c *dominio.CambioEmpresa) { c.RazonSocial, c.Ubigeo = "", "x" }, []string{"razonSocial", "ubigeo"}},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			cam := cambioValido()
			c.mod(&cam)
			if got := campos(cam.Normalizar().Validar()); !slices.Equal(got, c.want) {
				t.Fatalf("campos con error %v, se esperaba %v", got, c.want)
			}
		})
	}
}

func TestCambioEmpresa_Normalizar(t *testing.T) {
	c := dominio.CambioEmpresa{RazonSocial: "  A  ", NombreComercial: new("   "), Telefono: new(" 9 "), DireccionFiscal: " D ", Ubigeo: " 020101 "}
	n := c.Normalizar()
	if n.RazonSocial != "A" || n.NombreComercial != nil || *n.Telefono != "9" || n.DireccionFiscal != "D" || n.Ubigeo != "020101" {
		t.Fatalf("normalizado %+v", n)
	}
}

// ORG-R6: Aplicar informa si cambió el domicilio fiscal y sube la versión.
func TestEmpresa_Aplicar(t *testing.T) {
	emp := dominio.Empresa{ID: uuid.New(), RUC: "20123456789", RazonSocial: "X", DireccionFiscal: "Av. Luzuriaga 123", Ubigeo: "020101", Version: 3}
	c := cambioValido()
	n, dom := emp.Aplicar(c)
	if dom || n.Version != 4 || n.RUC != emp.RUC || n.RazonSocial != c.RazonSocial {
		t.Fatalf("sin cambio de domicilio: %+v dom=%v", n, dom)
	}
	c.Ubigeo = "150101"
	if _, dom := emp.Aplicar(c); !dom {
		t.Fatal("cambio de ubigeo no detectado")
	}
	c = cambioValido()
	c.DireccionFiscal = "Otra"
	if _, dom := emp.Aplicar(c); !dom {
		t.Fatal("cambio de dirección no detectado")
	}
}

func datosValidos() dominio.DatosEstablecimiento {
	return dominio.DatosEstablecimiento{
		Nombre: "Almacén Norte", Codigo: "A01", CodigoSunat: "0001", EsAlmacen: true,
		Direccion: "Jr. Simón Bolívar 450", Ubigeo: "020101",
	}
}

// H-ORG-03: validaciones del establecimiento y reglas del código 0000.
func TestDatosEstablecimiento_Validar(t *testing.T) {
	casos := map[string]struct {
		mod    func(*dominio.DatosEstablecimiento)
		actual string
		want   []string
	}{
		"válido":                       {func(*dominio.DatosEstablecimiento) {}, "", nil},
		"sin nombre":                   {func(d *dominio.DatosEstablecimiento) { d.Nombre = " " }, "", []string{"nombre"}},
		"nombre largo":                 {func(d *dominio.DatosEstablecimiento) { d.Nombre = strings.Repeat("a", 101) }, "", []string{"nombre"}},
		"sin código":                   {func(d *dominio.DatosEstablecimiento) { d.Codigo = "" }, "", []string{"codigo"}},
		"código largo":                 {func(d *dominio.DatosEstablecimiento) { d.Codigo = strings.Repeat("a", 21) }, "", []string{"codigo"}},
		"código SUNAT de 3 dígitos":    {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "001" }, "", []string{"codigoSunat"}},
		"código SUNAT con letras":      {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "00A1" }, "", []string{"codigoSunat"}},
		"alta con 0000":                {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "0000" }, "", []string{"codigoSunat"}},
		"poner 0000 a otro":            {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "0000" }, "0003", []string{"codigoSunat"}},
		"quitar 0000":                  {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "0001" }, "0000", []string{"codigoSunat"}},
		"0000 se conserva":             {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "0000" }, "0000", nil},
		"código SUNAT editable (R174)": {func(d *dominio.DatosEstablecimiento) { d.CodigoSunat = "0007" }, "0002", nil},
		"sin función":                  {func(d *dominio.DatosEstablecimiento) { d.EsAlmacen, d.EsPuntoVenta = false, false }, "", []string{"esPuntoVenta"}},
		"solo punto de venta":          {func(d *dominio.DatosEstablecimiento) { d.EsAlmacen, d.EsPuntoVenta = false, true }, "", nil},
		"sin dirección":                {func(d *dominio.DatosEstablecimiento) { d.Direccion = "" }, "", []string{"direccion"}},
		"ubigeo inválido":              {func(d *dominio.DatosEstablecimiento) { d.Ubigeo = "1" }, "", []string{"ubigeo"}},
		"hereda sin 0000":              {func(d *dominio.DatosEstablecimiento) { d.HeredaDomicilioFiscal = true }, "", []string{"heredaDomicilioFiscal"}},
		"0000 hereda: dirección ignorada": {func(d *dominio.DatosEstablecimiento) {
			d.CodigoSunat, d.HeredaDomicilioFiscal, d.Direccion, d.Ubigeo = "0000", true, "", "x"
		}, "0000", nil},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			d := datosValidos()
			c.mod(&d)
			if got := campos(d.Normalizar().Validar(c.actual)); !slices.Equal(got, c.want) {
				t.Fatalf("campos con error %v, se esperaba %v", got, c.want)
			}
		})
	}
}

func TestEstablecimiento_NuevoYModificar(t *testing.T) {
	emp := dominio.Empresa{DireccionFiscal: "Av. Fiscal 1", Ubigeo: "150101"}
	id := uuid.New()
	e := dominio.NuevoEstablecimiento(id, datosValidos(), emp)
	if e.ID != id || !e.Activo || e.Version != 1 || e.Direccion != "Jr. Simón Bolívar 450" || e.Ubigeo != "020101" {
		t.Fatalf("nuevo %+v", e)
	}
	d := datosValidos()
	d.CodigoSunat, d.HeredaDomicilioFiscal = "0000", true
	m := e.Modificar(d, emp)
	if m.Version != 2 || m.Direccion != emp.DireccionFiscal || m.Ubigeo != emp.Ubigeo || !m.HeredaDomicilioFiscal {
		t.Fatalf("modificado (hereda) %+v", m)
	}
}

func TestEstablecimiento_ConActivo(t *testing.T) {
	e := dominio.Establecimiento{Activo: true, Version: 2}
	if n, cambio := e.ConActivo(true); cambio || n.Version != 2 {
		t.Fatal("activar un activo no debe cambiar nada")
	}
	n, cambio := e.ConActivo(false)
	if !cambio || n.Activo || n.Version != 3 {
		t.Fatalf("desactivar: %+v", n)
	}
}

// ORG-R6: solo sincroniza si hereda y difiere.
func TestEstablecimiento_SincronizarDomicilio(t *testing.T) {
	emp := dominio.Empresa{DireccionFiscal: "Nueva 1", Ubigeo: "150101"}
	e := dominio.Establecimiento{CodigoSunat: "0000", Direccion: "Vieja", Ubigeo: "020101", HeredaDomicilioFiscal: true, Version: 1}
	n, cambio := e.SincronizarDomicilio(emp)
	if !cambio || n.Direccion != "Nueva 1" || n.Ubigeo != "150101" || n.Version != 2 {
		t.Fatalf("sincronizado %+v", n)
	}
	if _, cambio := n.SincronizarDomicilio(emp); cambio {
		t.Fatal("ya sincronizado: no debe cambiar")
	}
	e.HeredaDomicilioFiscal = false
	if _, cambio := e.SincronizarDomicilio(emp); cambio {
		t.Fatal("sin herencia: no debe cambiar")
	}
}

// ORG-R5: el último punto de venta activo no se pierde.
func TestValidarUltimoPuntoVenta(t *testing.T) {
	pv := dominio.Establecimiento{Activo: true, EsPuntoVenta: true}
	inactivo := pv
	inactivo.Activo = false
	soloAlmacen := pv
	soloAlmacen.EsPuntoVenta = false

	var val *dominio.ErrValidacion
	if err := dominio.ValidarUltimoPuntoVenta(pv, inactivo, 1, "activo"); !errors.As(err, &val) || val.Campos["activo"] == nil {
		t.Fatalf("desactivar el último: %v", err)
	}
	if err := dominio.ValidarUltimoPuntoVenta(pv, soloAlmacen, 1, "esPuntoVenta"); !errors.As(err, &val) || val.Campos["esPuntoVenta"] == nil {
		t.Fatalf("quitar función al último: %v", err)
	}
	if err := dominio.ValidarUltimoPuntoVenta(pv, inactivo, 2, "activo"); err != nil {
		t.Fatalf("hay otro punto de venta: %v", err)
	}
	if err := dominio.ValidarUltimoPuntoVenta(soloAlmacen, dominio.Establecimiento{}, 1, "activo"); err != nil {
		t.Fatalf("no era punto de venta: %v", err)
	}
}

func TestErrores(t *testing.T) {
	if (dominio.Errores{}).Err() != nil {
		t.Fatal("sin errores debe ser nil")
	}
	errs := dominio.Errores{}
	errs.Agregar("b", "x")
	errs.Agregar("a", "y")
	err := errs.Err()
	if err == nil || err.Error() != "datos inválidos: a, b" {
		t.Fatalf("error %v", err)
	}
}
