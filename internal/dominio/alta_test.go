package dominio_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func solicitud() dominio.SolicitudAlta {
	return dominio.SolicitudAlta{RUC: "20131312955", RazonSocial: "Comercial S.A.C.", DireccionFiscal: "Av. Uno 1",
		Ubigeo: "150101", Dueno: dominio.DuenoAlta{Email: "dueno@prueba.test", Nombres: "Ana", Apellidos: "Pérez"}}
}

func TestSolicitudAlta_RUC(t *testing.T) {
	casos := map[string]string{
		"20131312955":  "", // SUNAT
		"20100047218":  "", // BCP
		"10000000006":  "", // persona natural
		"20000000010":  "", // r = 10 → 0
		"20000000061":  "", // r = 11 → 1
		"2013131295":   "Debe tener 11 dígitos.",
		"201313129555": "Debe tener 11 dígitos.",
		"2013131295X":  "Debe tener solo dígitos.",
		"30131312955":  "Debe empezar con 10, 15, 17 o 20.",
		"20131312954":  "El dígito verificador no es válido.",
		"":             "Debe tener 11 dígitos.",
	}
	for ruc, want := range casos {
		s := solicitud()
		s.RUC = ruc
		errs := s.Normalizar().Validar()
		if got := strings.Join(errs["ruc"], " "); got != want {
			t.Errorf("%q: %q; quiero %q", ruc, got, want)
		}
	}
}

func TestSolicitudAlta_Validar(t *testing.T) {
	if errs := solicitud().Validar(); len(errs) != 0 {
		t.Fatalf("válida: %v", errs)
	}
	s := dominio.SolicitudAlta{RUC: " 20131312955 ", Dueno: dominio.DuenoAlta{Email: "no-es-email", Nombres: "  "}}
	n := s.Normalizar()
	if n.RUC != "20131312955" || n.Dueno.Nombres != "" {
		t.Fatalf("normalizada = %+v", n)
	}
	got := campos(n.Validar())
	for _, c := range []string{"razonSocial", "direccionFiscal", "ubigeo", "duenoEmail", "duenoNombres", "duenoApellidos"} {
		if !slices.Contains(got, c) {
			t.Errorf("falta %s en %v", c, got)
		}
	}
	if slices.Contains(got, "ruc") {
		t.Errorf("ruc válido: %v", got)
	}
}

func TestPasoHecho(t *testing.T) {
	orden := []string{dominio.PasoDatos, dominio.PasoOrgIdP, dominio.PasoGrupos, dominio.PasoDuenoIdP, dominio.PasoInvitado, dominio.PasoCompleta}
	for i, avance := range orden {
		for j, p := range orden {
			if got := dominio.PasoHecho(avance, p); got != (j <= i) {
				t.Errorf("PasoHecho(%s, %s) = %v", avance, p, got)
			}
		}
	}
}

func TestNuevaSemilla(t *testing.T) {
	tid, est, tasa := uuid.New(), uuid.New(), uuid.New()
	hoy := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	s := solicitud()
	sem := dominio.NuevaSemilla(tid, est, tasa, hoy, s)
	e := sem.Empresa
	if e.ID != tid || e.RUC != s.RUC || e.Estado != dominio.EmpresaActiva || e.Version != 1 || e.VersionTasas != 1 || e.VersionModulos != 1 {
		t.Fatalf("empresa = %+v", e)
	}
	p := sem.Principal
	if p.ID != est || p.CodigoSunat != "0000" || p.Codigo != "PRINCIPAL" || !p.EsPuntoVenta || !p.EsAlmacen ||
		!p.HeredaDomicilioFiscal || p.Direccion != s.DireccionFiscal || p.Ubigeo != s.Ubigeo {
		t.Fatalf("principal = %+v", p)
	}
	ti := sem.TasaIGV
	if ti.ID != tasa || ti.CodigoTributo != "IGV" || ti.Porcentaje.String() != "18.00" || !ti.Predeterminada ||
		!ti.VigenteDesde.Equal(hoy) || ti.VigenteHasta != nil {
		t.Fatalf("IGV = %+v", ti)
	}
	m := sem.Modulos
	if !m.Inventario || !m.Caja || !m.Compras || !m.Promociones || !m.FacturacionElectronica {
		t.Fatalf("módulos = %+v", m)
	}
	if sem.Preferencias != dominio.PreferenciasPredeterminadas() || !sem.Preferencias.MfaObligatorioAdmins {
		t.Fatalf("preferencias = %+v", sem.Preferencias)
	}
	var series []string
	for _, sr := range sem.Series {
		if sr.EstablecimientoID != est {
			t.Fatalf("serie %s de otro establecimiento", sr.Serie)
		}
		series = append(series, sr.Tipo+":"+sr.Serie)
	}
	if want := []string{"01:F001", "03:B001", "07:FC01", "07:BC01", "NV:NV01"}; !slices.Equal(series, want) {
		t.Fatalf("series = %v (R234)", series)
	}
}

func TestNuevoDueno(t *testing.T) {
	u := dominio.NuevoDueno("sub-1", solicitud().Dueno, dominio.EstadoInvitado)
	if u.ID != "sub-1" || u.Email != "dueno@prueba.test" || !slices.Equal(u.Roles, []string{dominio.RolOwner}) ||
		!u.Establecimientos.Todos || u.Estado != dominio.EstadoInvitado || u.Version != 1 {
		t.Fatalf("dueño = %+v", u)
	}
}
