// Package modelo: tipos Go del subgrafo (gqlgen autobind) que no son los de
// dominio: entidades federadas con el ubigeo y los establecimientos como
// referencias (resueltas con DataLoader), tasas con decimal y fechas en
// texto (ADR-013) y el escalar DateTime.
package modelo

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Empresa (entidad @key). UbigeoCodigo lo resuelve el DataLoader de ubigeo.
type Empresa struct {
	ID              string
	Ruc             string
	RazonSocial     string
	NombreComercial *string
	DireccionFiscal string
	UbigeoCodigo    string
	Telefono        *string
	Email           *string
	Version         int
}

// DeEmpresa convierte la entidad de dominio.
func DeEmpresa(e dominio.Empresa) *Empresa {
	return &Empresa{
		ID: e.ID.String(), Ruc: e.RUC, RazonSocial: e.RazonSocial, NombreComercial: e.NombreComercial,
		DireccionFiscal: e.DireccionFiscal, UbigeoCodigo: e.Ubigeo, Telefono: e.Telefono, Email: e.Email,
		Version: e.Version,
	}
}

// Establecimiento (entidad @key).
type Establecimiento struct {
	ID           string
	Nombre       string
	Codigo       string
	CodigoSunat  string
	EsPuntoVenta bool
	EsAlmacen    bool
	Direccion    string
	UbigeoCodigo string
	Activo       bool
	Version      int
}

// DeEstablecimiento convierte la entidad de dominio.
func DeEstablecimiento(e dominio.Establecimiento) *Establecimiento {
	return &Establecimiento{
		ID: e.ID.String(), Nombre: e.Nombre, Codigo: e.Codigo, CodigoSunat: e.CodigoSunat,
		EsPuntoVenta: e.EsPuntoVenta, EsAlmacen: e.EsAlmacen, Direccion: e.Direccion, UbigeoCodigo: e.Ubigeo,
		Activo: e.Activo, Version: e.Version,
	}
}

// DeEstablecimientos convierte la lista.
func DeEstablecimientos(es []dominio.Establecimiento) []*Establecimiento {
	out := make([]*Establecimiento, 0, len(es))
	for _, e := range es {
		out = append(out, DeEstablecimiento(e))
	}
	return out
}

// UsuarioEmpresa (entidad @key). Email, documento y teléfono los resuelve un
// resolver que exige usuarios:gestionar; los establecimientos, el
// DataLoader (vacío si TodosEstablecimientos, como establecimientoIds en
// REST y en los eventos).
type UsuarioEmpresa struct {
	ID                    string
	Nombres               string
	Apellidos             string
	Roles                 []string
	TodosEstablecimientos bool
	Estado                string
	Version               int

	Email           string
	TipoDocumento   *string
	NumeroDocumento *string
	Telefono        *string
}

// DeUsuario convierte la entidad de dominio.
func DeUsuario(u dominio.UsuarioEmpresa) *UsuarioEmpresa {
	roles := u.Roles
	if roles == nil {
		roles = []string{}
	}
	return &UsuarioEmpresa{
		ID: u.ID, Nombres: u.Nombres, Apellidos: u.Apellidos, Roles: roles,
		TodosEstablecimientos: u.Establecimientos.Todos, Estado: u.Estado, Version: u.Version,
		Email: u.Email, TipoDocumento: u.TipoDocumento, NumeroDocumento: u.NumeroDocumento, Telefono: u.Telefono,
	}
}

// UsuarioEmpresaPagina del contrato (L2).
type UsuarioEmpresaPagina struct {
	Items  []*UsuarioEmpresa
	Total  int
	Pagina int
	Tamano int
}

// TasaImpuesto: porcentaje como decimal en texto (ADR-013) y fechas
// AAAA-MM-DD.
type TasaImpuesto struct {
	ID             string
	CodigoTributo  string
	Nombre         string
	Porcentaje     string
	VigenteDesde   string
	VigenteHasta   *string
	Predeterminada bool
}

// DeTasa convierte la entidad de dominio.
func DeTasa(t dominio.TasaImpuesto) *TasaImpuesto {
	out := &TasaImpuesto{
		ID: t.ID.String(), CodigoTributo: t.CodigoTributo, Nombre: t.Nombre, Porcentaje: t.Porcentaje.String(),
		VigenteDesde: t.VigenteDesde.Format(dominio.FormatoFecha), Predeterminada: t.Predeterminada,
	}
	if t.VigenteHasta != nil {
		h := t.VigenteHasta.Format(dominio.FormatoFecha)
		out.VigenteHasta = &h
	}
	return out
}

// DateTime: instante ISO-8601 con milisegundos y desplazamiento
// (horaServidor en America/Lima: -05:00; ADR-012).
type DateTime time.Time

// FormatoDateTime del escalar DateTime.
const FormatoDateTime = "2006-01-02T15:04:05.000Z07:00"

// MarshalGQL escribe el escalar.
func (d DateTime) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(time.Time(d).Format(FormatoDateTime)))
}

// UnmarshalGQL lee el escalar (RFC 3339). Ningún argumento lo usa hoy.
func (d *DateTime) UnmarshalGQL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("DateTime debe ser texto")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	*d = DateTime(t)
	return err
}

// IsEntity: entidades federadas (fedruntime.Entity, _Entity).
func (Empresa) IsEntity() {}

// IsEntity: entidad federada.
func (Establecimiento) IsEntity() {}

// IsEntity: entidad federada.
func (UsuarioEmpresa) IsEntity() {}
