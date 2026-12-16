package aplicacion_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func entornoConfig(t *testing.T) (context.Context, *memoria, *aplicacion.Servicio, *identidad.Memoria) {
	t.Helper()
	tid := uuid.New()
	m := nuevaMemoria(tid)
	idp := identidad.NuevaMemoria()
	return tenant.With(t.Context(), tid), m, aplicacion.NuevoServicio(m, idp, aplicacion.ConReloj(reloj)), idp
}

func fecha(y int, mes time.Month, d int) time.Time { return dominio.Fecha(y, mes, d) }

// igv18 siembra la tasa IGV 18 % predeterminada vigente desde 2020.
func (m *memoria) igv18() dominio.TasaImpuesto {
	t := dominio.TasaImpuesto{ID: uuid.New(), CodigoTributo: "IGV", Nombre: "IGV 18 %", Porcentaje: 1800,
		VigenteDesde: fecha(2020, 1, 1), Predeterminada: true, Version: 1}
	m.tasas[t.ID] = t
	return t
}

func datosTasa(nombre, porcentaje string, pred bool, desde time.Time, hasta *time.Time) dominio.DatosTasa {
	return dominio.DatosTasa{CodigoTributo: "IGV", Nombre: nombre, Porcentaje: porcentaje, VigenteDesde: desde,
		VigenteHasta: hasta, Predeterminada: pred}
}

func TestConfiguracion_SinTenant(t *testing.T) {
	s := aplicacion.NuevoServicio(nuevaMemoria(uuid.New()), identidad.NuevaMemoria())
	ctx := t.Context()
	errs := []error{}
	_, err := s.RegistrarTasa(ctx, actor, dominio.DatosTasa{})
	errs = append(errs, err)
	_, err = s.ModificarTasa(ctx, actor, uuid.New(), 1, dominio.DatosTasa{})
	errs = append(errs, err)
	_, err = s.CerrarVigenciaTasa(ctx, actor, uuid.New(), 1, time.Time{})
	errs = append(errs, err)
	_, err = s.ModificarModulos(ctx, actor, 1, dominio.EstadoModulos{})
	errs = append(errs, err)
	_, err = s.ModificarPreferencias(ctx, actor, 1, dominio.DatosPreferencias{})
	errs = append(errs, err)
	for i, err := range errs {
		if !errors.Is(err, aplicacion.ErrSinTenant) {
			t.Errorf("caso %d: %v", i, err)
		}
	}
}

// H-ORG-04: alta, evento con todas las tasas y versión por tenant (R191).
func TestRegistrarTasa(t *testing.T) {
	ctx, m, s, _ := entornoConfig(t)
	igv := m.igv18()
	nueva, err := s.RegistrarTasa(ctx, actor, datosTasa(" IGV 10,5 % ", "10.50", false, fecha(2026, 1, 1), new(fecha(2026, 12, 31))))
	if err != nil {
		t.Fatal(err)
	}
	if nueva.Version != 1 || nueva.Nombre != "IGV 10,5 %" || nueva.Porcentaje != 1050 || nueva.ID.Version() != 7 {
		t.Fatalf("tasa %+v", nueva)
	}
	if m.empresa.VersionTasas != 2 || len(m.eventos) != 1 {
		t.Fatalf("versión %d, eventos %d", m.empresa.VersionTasas, len(m.eventos))
	}
	ev := m.eventos[0]
	data, ok := ev.Data.(aplicacion.TasasVista)
	if ev.Tipo != aplicacion.TipoTasasImpuestoActualizadas || ev.Agregado != m.tid || ev.Version != 2 || !ok || len(data.Tasas) != 2 ||
		data.Tasas[0].ID != igv.ID || data.Tasas[1].Porcentaje != "10.50" || *data.Tasas[1].VigenteHasta != "2026-12-31" {
		t.Fatalf("evento %+v", ev)
	}
	if a := m.auditoria[0]; a.Accion != aplicacion.AccionCrear || a.Entidad != aplicacion.EntidadTasaImpuesto ||
		a.EntidadID != nueva.ID.String() || a.Antes != nil || a.Actor != actor {
		t.Fatalf("auditoría %+v", a)
	}
}

func TestRegistrarTasa_Validaciones(t *testing.T) {
	ctx, m, s, _ := entornoConfig(t)
	m.igv18()
	// T1 escenario 7: IGV 150 → 422 (L7).
	if c := camposError(t, func() error {
		_, err := s.RegistrarTasa(ctx, actor, datosTasa("IGV 150", "150.00", false, fecha(2027, 1, 1), nil))
		return err
	}()); c["porcentaje"] == nil {
		t.Fatalf("%v", c)
	}
	// Superponer dos tasas IGV con el mismo nombre → 422 con el campo.
	if c := camposError(t, func() error {
		_, err := s.RegistrarTasa(ctx, actor, datosTasa("IGV 18 %", "18.00", false, fecha(2027, 1, 1), nil))
		return err
	}()); len(c["vigenteDesde"]) != 1 || c["vigenteDesde"][0] != dominio.MsgSolapeVigencia {
		t.Fatalf("%v", c)
	}
	// Segunda predeterminada en las mismas fechas.
	if c := camposError(t, func() error {
		_, err := s.RegistrarTasa(ctx, actor, datosTasa("IGV 15 %", "15.00", true, fecha(2027, 1, 1), nil))
		return err
	}()); c["predeterminada"] == nil {
		t.Fatalf("%v", c)
	}
	if len(m.eventos) != 0 || m.empresa.VersionTasas != 1 || len(m.tasas) != 1 {
		t.Fatal("un rechazo no debe guardar ni publicar")
	}
	// La restricción de la BD (segunda barrera) también se traduce al campo.
	m.falloBD = dominio.ErrPredeterminadaDuplicada
	if c := camposError(t, func() error {
		_, err := s.RegistrarTasa(ctx, actor, datosTasa("ISC", "10.00", false, fecha(2027, 1, 1), nil))
		return err
	}()); c["predeterminada"] == nil {
		t.Fatalf("%v", c)
	}
	m.falloBD = errors.New("bd caída")
	if _, err := s.RegistrarTasa(ctx, actor, datosTasa("ISC", "10.00", false, fecha(2027, 1, 1), nil)); !errors.Is(err, m.falloBD) {
		t.Fatal(err)
	}
}

// ORG-R4: solo se modifica una tasa futura; If-Match.
func TestModificarTasa(t *testing.T) {
	ctx, m, s, _ := entornoConfig(t)
	igv := m.igv18()
	if _, err := s.ModificarTasa(ctx, actor, uuid.New(), 1, datosTasa("X", "1.00", false, fecha(2027, 1, 1), nil)); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if c := camposError(t, func() error {
		_, err := s.ModificarTasa(ctx, actor, igv.ID, 1, datosTasa("IGV 18 %", "19.00", true, fecha(2020, 1, 1), nil))
		return err
	}()); c["vigenteDesde"] == nil {
		t.Fatalf("vigente: %v", c)
	}
	futura, err := s.RegistrarTasa(ctx, actor, datosTasa("IGV 15 %", "15.00", false, fecha(2027, 1, 1), new(fecha(2027, 12, 31))))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModificarTasa(ctx, actor, futura.ID, 9, datosTasa("IGV 15 %", "12.00", false, fecha(2027, 1, 1), nil)); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	if c := camposError(t, func() error {
		_, err := s.ModificarTasa(ctx, actor, futura.ID, 1, datosTasa("IGV 15 %", "1500", false, fecha(2027, 1, 1), nil))
		return err
	}()); c["porcentaje"] == nil {
		t.Fatalf("%v", c)
	}
	// Pasarla a predeterminada choca con IGV 18 % (sin fin).
	if c := camposError(t, func() error {
		_, err := s.ModificarTasa(ctx, actor, futura.ID, 1, datosTasa("IGV 15 %", "15.00", true, fecha(2027, 1, 1), nil))
		return err
	}()); c["predeterminada"] == nil {
		t.Fatalf("%v", c)
	}
	n, err := s.ModificarTasa(ctx, actor, futura.ID, 1, datosTasa("IGV 15 %", "12.00", false, fecha(2027, 2, 1), nil))
	if err != nil || n.Version != 2 || n.Porcentaje != 1200 || n.VigenteHasta != nil {
		t.Fatalf("%v %+v", err, n)
	}
	if m.empresa.VersionTasas != 3 || len(m.eventos) != 2 || m.eventos[1].Version != 3 {
		t.Fatalf("versión %d eventos %d", m.empresa.VersionTasas, len(m.eventos))
	}
	if a := m.auditoria[len(m.auditoria)-1]; a.Accion != aplicacion.AccionModificar || a.Antes == nil {
		t.Fatalf("auditoría %+v", a)
	}
}

func TestCerrarVigenciaTasa(t *testing.T) {
	ctx, m, s, _ := entornoConfig(t)
	igv := m.igv18()
	hoy := dominio.HoyLima(reloj())
	if _, err := s.CerrarVigenciaTasa(ctx, actor, uuid.New(), 1, hoy); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if _, err := s.CerrarVigenciaTasa(ctx, actor, igv.ID, 2, hoy); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	if c := camposError(t, func() error {
		_, err := s.CerrarVigenciaTasa(ctx, actor, igv.ID, 1, hoy.AddDate(0, 0, -1))
		return err
	}()); c["vigenteHasta"] == nil {
		t.Fatalf("antes de hoy: %v", c)
	}
	// IGV 18 % hasta 2026-12-31, y luego otra IGV 18 % desde 2027 (contigua).
	cerrada, err := s.CerrarVigenciaTasa(ctx, actor, igv.ID, 1, fecha(2026, 12, 31))
	if err != nil || cerrada.Version != 2 || !cerrada.VigenteHasta.Equal(fecha(2026, 12, 31)) {
		t.Fatalf("%v %+v", err, cerrada)
	}
	if a := m.auditoria[0]; a.Accion != aplicacion.AccionCerrarVigencia {
		t.Fatalf("auditoría %+v", a)
	}
	nueva, err := s.RegistrarTasa(ctx, actor, datosTasa("IGV 18 %", "18.00", true, fecha(2027, 1, 1), nil))
	if err != nil {
		t.Fatal(err)
	}
	// Alargar la primera choca con la nueva (mismo nombre) → vigenteHasta.
	if c := camposError(t, func() error {
		_, err := s.CerrarVigenciaTasa(ctx, actor, igv.ID, 2, fecha(2027, 1, 1))
		return err
	}()); len(c["vigenteHasta"]) != 1 || c["vigenteHasta"][0] != dominio.MsgSolapeVigencia {
		t.Fatalf("%v", c)
	}
	// Predeterminada en conflicto al cerrar → también vigenteHasta.
	m.falloBD = dominio.ErrPredeterminadaDuplicada
	if c := camposError(t, func() error {
		_, err := s.CerrarVigenciaTasa(ctx, actor, nueva.ID, 1, fecha(2030, 1, 1))
		return err
	}()); len(c["vigenteHasta"]) != 1 || c["vigenteHasta"][0] != dominio.MsgPredeterminadaDuplicada {
		t.Fatalf("%v", c)
	}
	m.falloBD = nil
	// La misma fecha: sin cambio, sin evento.
	evs := len(m.eventos)
	if r, err := s.CerrarVigenciaTasa(ctx, actor, igv.ID, 2, fecha(2026, 12, 31)); err != nil || r.Version != 2 || len(m.eventos) != evs {
		t.Fatalf("misma fecha: %v %+v", err, r)
	}
	if m.empresa.VersionTasas != 3 {
		t.Fatalf("versión de tasas %d", m.empresa.VersionTasas)
	}
}

// H-ORG-05 y ADR-014.
func TestModificarModulos(t *testing.T) {
	ctx, m, s, _ := entornoConfig(t)
	todos := dominio.EstadoModulos{Inventario: true, Caja: true, Compras: true, Promociones: true, FacturacionElectronica: true}
	m.modulos = todos
	if _, err := s.ModificarModulos(ctx, actor, 2, todos); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	// Sin cambio: misma versión, sin evento.
	if r, err := s.ModificarModulos(ctx, actor, 1, todos); err != nil || r.Version != 1 || len(m.eventos) != 0 {
		t.Fatalf("%v %+v", err, r)
	}
	sinInv := todos
	sinInv.Inventario = false
	r, err := s.ModificarModulos(ctx, actor, 1, sinInv)
	if err != nil || r.Version != 2 || m.empresa.VersionModulos != 2 || m.modulos != sinInv {
		t.Fatalf("%v %+v", err, r)
	}
	ev := m.eventos[0].Data.(aplicacion.ModulosEventoVista)
	if m.eventos[0].Tipo != aplicacion.TipoModulosEmpresaActualizados || m.eventos[0].Version != 2 || ev.RequiereAjusteInicial ||
		ev.Modulos.Inventario || ev.Modulos.Version != 2 {
		t.Fatalf("evento %+v", m.eventos[0])
	}
	if _, err := s.ModificarModulos(ctx, actor, 2, todos); err != nil {
		t.Fatal(err)
	}
	if ev := m.eventos[1].Data.(aplicacion.ModulosEventoVista); !ev.RequiereAjusteInicial {
		t.Fatal("reactivar INVENTARIO debe pedir ajuste inicial")
	}
	if a := m.auditoria[1]; a.Entidad != aplicacion.EntidadModulos || a.EntidadID != m.tid.String() || a.Antes == nil {
		t.Fatalf("auditoría %+v", a)
	}
}

// H-ORG-06: validación, versión, evento y recálculo de mfa_requerido (R48, R54).
func TestModificarPreferencias(t *testing.T) {
	ctx, m, s, idp := entornoConfig(t)
	m.admins = []string{"owner-1", "admin-2"}
	m.mfaOtra["admin-2"] = true // admin en otra empresa con MFA
	base := dominio.PreferenciasPredeterminadas().DatosPreferencias

	if _, err := s.ModificarPreferencias(ctx, actor, 3, base); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	malas := base
	malas.ImpresionCopias = 9
	if c := camposError(t, func() error { _, err := s.ModificarPreferencias(ctx, actor, 1, malas); return err }()); c["impresionCopias"] == nil {
		t.Fatalf("%v", c)
	}
	if r, err := s.ModificarPreferencias(ctx, actor, 1, base); err != nil || r.Version != 1 || len(m.eventos) != 0 {
		t.Fatalf("sin cambio: %v %+v", err, r)
	}
	d := base
	d.ImpresionCopias = 2
	r, err := s.ModificarPreferencias(ctx, actor, 1, d)
	if err != nil || r.Version != 2 || m.prefs == nil || m.prefs.ImpresionCopias != 2 || idp.Llamadas() != 0 {
		t.Fatalf("copias: %v %+v (IdP %d)", err, r, idp.Llamadas())
	}
	if ev := m.eventos[0]; ev.Tipo != aplicacion.TipoConfiguracionActualizada || ev.Version != 2 || ev.Agregado != m.tid {
		t.Fatalf("evento %+v", ev)
	}

	// Apagar el MFA: owner-1 queda sin MFA; admin-2 lo sigue necesitando por la otra empresa.
	d.MfaObligatorioAdmins = false
	if _, err := s.ModificarPreferencias(ctx, actor, 2, d); err != nil {
		t.Fatal(err)
	}
	if v, ok := idp.MfaRequerido("owner-1"); !ok || v {
		t.Fatalf("owner-1: %v %v", v, ok)
	}
	if v, ok := idp.MfaRequerido("admin-2"); !ok || !v {
		t.Fatalf("admin-2: %v %v", v, ok)
	}
	if v, ok := idp.MfaOrganizacion(m.tid); !ok || v {
		t.Fatalf("organización: %v %v", v, ok)
	}

	// IdP caído: ErrIdentidad y nada guardado.
	idp.Fallo = errors.New("timeout")
	d.MfaObligatorioAdmins = true
	evs := len(m.eventos)
	if _, err := s.ModificarPreferencias(ctx, actor, 3, d); !errors.Is(err, aplicacion.ErrIdentidad) || !errors.Is(err, idp.Fallo) {
		t.Fatalf("IdP caído: %v", err)
	}
	if m.prefs.Version != 3 || m.prefs.MfaObligatorioAdmins || len(m.eventos) != evs {
		t.Fatalf("la tx no se deshizo: %+v", m.prefs)
	}
	// Sin owner/admin, solo el atributo de la organización (también falla).
	m.admins = nil
	if _, err := s.ModificarPreferencias(ctx, actor, 3, d); !errors.Is(err, aplicacion.ErrIdentidad) {
		t.Fatalf("organización con IdP caído: %v", err)
	}
	idp.Fallo = nil
	if r, err := s.ModificarPreferencias(ctx, actor, 3, d); err != nil || r.Version != 4 {
		t.Fatalf("reintento: %v %+v", err, r)
	}
	if v, _ := idp.MfaOrganizacion(m.tid); !v {
		t.Fatal("el reintento debe fijar el atributo de la organización")
	}
}
