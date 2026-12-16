package aplicacion_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// memoria es un doble en memoria del repositorio de un tenant: EnTx
// descarta los cambios si fn falla (como el rollback).
type memoria struct {
	tid       uuid.UUID
	empresa   *dominio.Empresa
	ests      map[uuid.UUID]dominio.Establecimiento
	auditoria []aplicacion.Auditoria
	eventos   []aplicacion.Evento
	fallo     error // si no es nil, Publicar falla

	tasas   map[uuid.UUID]dominio.TasaImpuesto
	modulos dominio.EstadoModulos
	prefs   *dominio.Preferencias // nil = sin fila
	admins  []string              // owner/admin de la empresa
	mfaOtra map[string]bool       // owner/admin en otra empresa con MFA (R54)
	falloBD error                 // si no es nil, InsertarTasa/GuardarTasa fallan (restricción de la BD)

	usuarios map[string]dominio.UsuarioEmpresa // usuarios_test.go
}

func nuevaMemoria(tid uuid.UUID) *memoria {
	return &memoria{
		tid: tid,
		empresa: &dominio.Empresa{ID: tid, RUC: "20123456789", RazonSocial: "Andina", DireccionFiscal: "Av. Fiscal 1",
			Ubigeo: "020101", Estado: dominio.EmpresaActiva, Version: 1, VersionTasas: 1, VersionModulos: 1},
		ests:     map[uuid.UUID]dominio.Establecimiento{},
		tasas:    map[uuid.UUID]dominio.TasaImpuesto{},
		mfaOtra:  map[string]bool{},
		usuarios: map[string]dominio.UsuarioEmpresa{},
	}
}

func (m *memoria) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	if id, ok := tenant.From(ctx); !ok || id != m.tid {
		return errors.New("tenant del contexto distinto")
	}
	emp := *m.empresa
	ests, tasas, mods := maps.Clone(m.ests), maps.Clone(m.tasas), m.modulos
	var prefs *dominio.Preferencias
	if m.prefs != nil {
		prefs = new(*m.prefs)
	}
	aud, evs := len(m.auditoria), len(m.eventos)
	usrs := maps.Clone(m.usuarios)
	if err := fn(m); err != nil {
		*m.empresa, m.ests, m.tasas, m.modulos, m.prefs, m.usuarios = emp, ests, tasas, mods, prefs, usrs
		m.auditoria, m.eventos = m.auditoria[:aud], m.eventos[:evs]
		return err
	}
	return nil
}

func (m *memoria) Tasas(context.Context) ([]dominio.TasaImpuesto, error) {
	out := slices.Collect(maps.Values(m.tasas))
	slices.SortFunc(out, func(a, b dominio.TasaImpuesto) int { return a.VigenteDesde.Compare(b.VigenteDesde) })
	return out, nil
}

func (m *memoria) TasaParaActualizar(_ context.Context, id uuid.UUID) (dominio.TasaImpuesto, error) {
	t, ok := m.tasas[id]
	if !ok {
		return dominio.TasaImpuesto{}, dominio.ErrNoEncontrado
	}
	return t, nil
}

func (m *memoria) InsertarTasa(_ context.Context, t dominio.TasaImpuesto, _ string) error {
	if m.falloBD != nil {
		return m.falloBD
	}
	m.tasas[t.ID] = t
	return nil
}

func (m *memoria) GuardarTasa(_ context.Context, t dominio.TasaImpuesto) error {
	if m.falloBD != nil {
		return m.falloBD
	}
	m.tasas[t.ID] = t
	return nil
}

func (m *memoria) FijarVersionTasas(_ context.Context, _ uuid.UUID, v int) error {
	m.empresa.VersionTasas = v
	return nil
}

func (m *memoria) Modulos(context.Context) (dominio.EstadoModulos, error) { return m.modulos, nil }

func (m *memoria) GuardarModulos(_ context.Context, e dominio.EstadoModulos, _ string) error {
	m.modulos = e
	return nil
}

func (m *memoria) FijarVersionModulos(_ context.Context, _ uuid.UUID, v int) error {
	m.empresa.VersionModulos = v
	return nil
}

func (m *memoria) Preferencias(context.Context) (dominio.Preferencias, error) {
	if m.prefs == nil {
		return dominio.PreferenciasPredeterminadas(), nil
	}
	return *m.prefs, nil
}

func (m *memoria) GuardarPreferencias(_ context.Context, p dominio.Preferencias, _ string) error {
	m.prefs = &p
	return nil
}

func (m *memoria) AdministradoresEmpresa(context.Context) ([]string, error) { return m.admins, nil }

// MfaRequerido: R54 con las preferencias de esta empresa (ya cambiadas en la
// tx) y las de otras empresas (mfaOtra).
func (m *memoria) MfaRequerido(ctx context.Context, u string) (bool, error) {
	p, _ := m.Preferencias(ctx)
	admin := slices.Contains(m.admins, u) || dominio.EsAdministrador(m.usuarios[u].Roles)
	return (admin && p.MfaObligatorioAdmins) || m.mfaOtra[u], nil
}

func (m *memoria) EmpresaParaActualizar(_ context.Context, id uuid.UUID) (dominio.Empresa, error) {
	if m.empresa == nil || m.empresa.ID != id {
		return dominio.Empresa{}, dominio.ErrNoEncontrado
	}
	return *m.empresa, nil
}

func (m *memoria) GuardarEmpresa(_ context.Context, e dominio.Empresa, _ string) error {
	*m.empresa = e
	return nil
}

func (m *memoria) ExisteUbigeo(_ context.Context, u string) (bool, error) {
	return u == "020101" || u == "150101", nil
}

func (m *memoria) EstablecimientoParaActualizar(_ context.Context, id uuid.UUID) (dominio.Establecimiento, error) {
	e, ok := m.ests[id]
	if !ok {
		return dominio.Establecimiento{}, dominio.ErrNoEncontrado
	}
	return e, nil
}

func (m *memoria) DomicilioFiscal(context.Context) (*dominio.Establecimiento, error) {
	for _, e := range m.ests {
		if e.CodigoSunat == dominio.CodigoDomicilioFiscal {
			return &e, nil
		}
	}
	return nil, nil
}

func (m *memoria) Duplicados(_ context.Context, d dominio.DatosEstablecimiento, excluir uuid.UUID) (aplicacion.Duplicados, error) {
	var dup aplicacion.Duplicados
	for id, e := range m.ests {
		if id == excluir {
			continue
		}
		dup.Nombre = dup.Nombre || strings.EqualFold(e.Nombre, d.Nombre)
		dup.Codigo = dup.Codigo || strings.EqualFold(e.Codigo, d.Codigo)
		dup.CodigoSunat = dup.CodigoSunat || e.CodigoSunat == d.CodigoSunat
	}
	return dup, nil
}

func (m *memoria) PuntosVentaActivos(context.Context) (int, error) {
	n := 0
	for _, e := range m.ests {
		if e.PuntoVentaActivo() {
			n++
		}
	}
	return n, nil
}

func (m *memoria) InsertarEstablecimiento(_ context.Context, e dominio.Establecimiento, _ string) error {
	m.ests[e.ID] = e
	return nil
}

func (m *memoria) GuardarEstablecimiento(_ context.Context, e dominio.Establecimiento, _ string) error {
	m.ests[e.ID] = e
	return nil
}

func (m *memoria) Auditar(_ context.Context, a aplicacion.Auditoria) error {
	m.auditoria = append(m.auditoria, a)
	return nil
}

func (m *memoria) Publicar(_ context.Context, e aplicacion.Evento) error {
	if m.fallo != nil {
		return m.fallo
	}
	m.eventos = append(m.eventos, e)
	return nil
}

// principal agrega el establecimiento 0000 (hereda el domicilio fiscal).
func (m *memoria) principal() dominio.Establecimiento {
	e := dominio.Establecimiento{ID: uuid.New(), Nombre: "Principal", Codigo: "P", CodigoSunat: "0000",
		EsPuntoVenta: true, EsAlmacen: true, Direccion: m.empresa.DireccionFiscal, Ubigeo: m.empresa.Ubigeo,
		HeredaDomicilioFiscal: true, Activo: true, Version: 1}
	m.ests[e.ID] = e
	return e
}

const actor = "sub-admin"

// reloj: 2026-12-15 10:00 en Lima.
func reloj() time.Time { return time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC) }

func entorno(t *testing.T) (context.Context, *memoria, *aplicacion.Servicio) {
	t.Helper()
	tid := uuid.New()
	m := nuevaMemoria(tid)
	return tenant.With(t.Context(), tid), m, aplicacion.NuevoServicio(m, identidad.NuevaMemoria(), aplicacion.ConReloj(reloj))
}

func datos(nombre, codigo, sunat string) dominio.DatosEstablecimiento {
	return dominio.DatosEstablecimiento{Nombre: nombre, Codigo: codigo, CodigoSunat: sunat, EsAlmacen: true,
		Direccion: "Jr. Bolívar 450", Ubigeo: "020101"}
}

func camposError(t *testing.T, err error) map[string][]string {
	t.Helper()
	var val *dominio.ErrValidacion
	if !errors.As(err, &val) {
		t.Fatalf("se esperaba ErrValidacion, fue %v", err)
	}
	return val.Campos
}

func cambio() dominio.CambioEmpresa {
	return dominio.CambioEmpresa{RazonSocial: "Andina SAC", DireccionFiscal: "Av. Fiscal 1", Ubigeo: "020101"}
}

func TestSinTenant(t *testing.T) {
	s := aplicacion.NuevoServicio(nuevaMemoria(uuid.New()), identidad.NuevaMemoria())
	ctx := t.Context()
	if _, err := s.ModificarEmpresa(ctx, actor, 1, cambio()); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatal(err)
	}
	if _, err := s.CrearEstablecimiento(ctx, actor, datos("A", "A", "0001")); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatal(err)
	}
	if _, err := s.ModificarEstablecimiento(ctx, actor, uuid.New(), 1, datos("A", "A", "0001")); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatal(err)
	}
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, uuid.New(), false); !errors.Is(err, aplicacion.ErrSinTenant) {
		t.Fatal(err)
	}
}

// H-ORG-01: modifica, audita y publica EmpresaActualizada con el estado completo.
func TestModificarEmpresa(t *testing.T) {
	ctx, m, s := entorno(t)
	c := cambio()
	c.Email = new("contacto@andina.pe")
	emp, err := s.ModificarEmpresa(ctx, actor, 1, c)
	if err != nil {
		t.Fatal(err)
	}
	if emp.Version != 2 || emp.RazonSocial != "Andina SAC" || emp.RUC != "20123456789" {
		t.Fatalf("empresa %+v", emp)
	}
	if len(m.eventos) != 1 || m.eventos[0].Tipo != aplicacion.TipoEmpresaActualizada || m.eventos[0].Version != 2 ||
		m.eventos[0].Agregado != m.tid {
		t.Fatalf("eventos %+v", m.eventos)
	}
	if v := m.eventos[0].Data.(aplicacion.EmpresaVista); v.Email == nil || *v.Email != "contacto@andina.pe" {
		t.Fatalf("data %+v", v)
	}
	a := m.auditoria[0]
	if a.Actor != actor || a.Accion != aplicacion.AccionModificar || a.Entidad != aplicacion.EntidadEmpresa ||
		a.Antes.(aplicacion.EmpresaVista).Version != 1 || a.Despues.(aplicacion.EmpresaVista).Version != 2 {
		t.Fatalf("auditoría %+v", a)
	}
}

func TestModificarEmpresa_Errores(t *testing.T) {
	ctx, m, s := entorno(t)
	if _, err := s.ModificarEmpresa(ctx, actor, 7, cambio()); !errors.Is(err, dominio.ErrVersion) {
		t.Fatalf("versión vieja: %v", err)
	}
	c := cambio()
	c.Ubigeo = "999999"
	if campos := camposError(t, mustErr(s.ModificarEmpresa(ctx, actor, 1, c))); campos["ubigeo"] == nil {
		t.Fatalf("ubigeo inexistente: %v", campos)
	}
	c.Ubigeo, c.RazonSocial = "x", ""
	campos := camposError(t, mustErr(s.ModificarEmpresa(ctx, actor, 1, c)))
	if len(campos) != 2 || len(campos["ubigeo"]) != 1 {
		t.Fatalf("formato: %v", campos)
	}
	m.empresa.ID = uuid.New() // la empresa no es del tenant
	if _, err := s.ModificarEmpresa(ctx, actor, 1, cambio()); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("sin empresa: %v", err)
	}
	if len(m.eventos) != 0 || len(m.auditoria) != 0 {
		t.Fatal("un error no debe publicar ni auditar")
	}
}

func mustErr[T any](_ T, err error) error { return err }

// ORG-R6: cambiar el domicilio fiscal sincroniza el 0000 que lo hereda.
func TestModificarEmpresa_SincronizaDomicilioFiscal(t *testing.T) {
	ctx, m, s := entorno(t)
	p := m.principal()
	c := cambio()
	c.DireccionFiscal, c.Ubigeo = "Jr. Nuevo 5", "150101"
	if _, err := s.ModificarEmpresa(ctx, actor, 1, c); err != nil {
		t.Fatal(err)
	}
	got := m.ests[p.ID]
	if got.Direccion != "Jr. Nuevo 5" || got.Ubigeo != "150101" || got.Version != 2 {
		t.Fatalf("0000 %+v", got)
	}
	if len(m.eventos) != 2 || m.eventos[1].Tipo != aplicacion.TipoEstablecimientoActualizado || m.eventos[1].Agregado != p.ID {
		t.Fatalf("eventos %+v", m.eventos)
	}
	if m.auditoria[1].Accion != aplicacion.AccionSincronizarDomicilio {
		t.Fatalf("auditoría %+v", m.auditoria[1])
	}

	// Sin herencia: el 0000 no cambia.
	p = m.ests[p.ID]
	p.HeredaDomicilioFiscal = false
	m.ests[p.ID] = p
	c.DireccionFiscal = "Otra 9"
	if _, err := s.ModificarEmpresa(ctx, actor, 2, c); err != nil {
		t.Fatal(err)
	}
	if m.ests[p.ID].Direccion != "Jr. Nuevo 5" || len(m.eventos) != 3 {
		t.Fatalf("sin herencia: %+v, %d eventos", m.ests[p.ID], len(m.eventos))
	}
}

// Sin establecimiento 0000 (empresa a medio sembrar), cambiar el domicilio no falla.
func TestModificarEmpresa_SinDomicilioFiscal(t *testing.T) {
	ctx, m, s := entorno(t)
	c := cambio()
	c.DireccionFiscal = "Otra"
	if _, err := s.ModificarEmpresa(ctx, actor, 1, c); err != nil || len(m.eventos) != 1 {
		t.Fatalf("%v, %d eventos", err, len(m.eventos))
	}
}

// Un fallo del outbox revierte todo (misma transacción).
func TestModificarEmpresa_FalloRevierte(t *testing.T) {
	ctx, m, s := entorno(t)
	m.fallo = errors.New("outbox caído")
	if _, err := s.ModificarEmpresa(ctx, actor, 1, cambio()); !errors.Is(err, m.fallo) {
		t.Fatal(err)
	}
	if m.empresa.Version != 1 || len(m.auditoria) != 0 {
		t.Fatal("no se revirtió")
	}
}

// H-ORG-03: alta, unicidad (L3) y 0000 reservado.
func TestCrearEstablecimiento(t *testing.T) {
	ctx, m, s := entorno(t)
	m.principal()
	e, err := s.CrearEstablecimiento(ctx, actor, datos(" Almacén Norte ", "A01", "0001"))
	if err != nil {
		t.Fatal(err)
	}
	if e.Nombre != "Almacén Norte" || !e.Activo || e.Version != 1 || e.ID.Version() != 7 {
		t.Fatalf("establecimiento %+v", e)
	}
	if len(m.eventos) != 1 || m.eventos[0].Tipo != aplicacion.TipoEstablecimientoActualizado || m.eventos[0].Version != 1 {
		t.Fatalf("eventos %+v", m.eventos)
	}
	if a := m.auditoria[0]; a.Accion != aplicacion.AccionCrear || a.Antes != nil || a.EntidadID != e.ID.String() {
		t.Fatalf("auditoría %+v", a)
	}

	campos := camposError(t, mustErr(s.CrearEstablecimiento(ctx, actor, datos("almacén norte", "a01", "0001"))))
	for _, c := range []string{"nombre", "codigo", "codigoSunat"} {
		if campos[c] == nil {
			t.Errorf("duplicado %s no detectado: %v", c, campos)
		}
	}
	campos = camposError(t, mustErr(s.CrearEstablecimiento(ctx, actor, datos("Otro", "B", "0000"))))
	if len(campos["codigoSunat"]) != 1 || !strings.Contains(campos["codigoSunat"][0], "reservado") {
		t.Fatalf("0000 reservado: %v", campos)
	}
	d := datos("Otro", "B", "0002")
	d.Ubigeo = "999999"
	if campos := camposError(t, mustErr(s.CrearEstablecimiento(ctx, actor, d))); campos["ubigeo"] == nil {
		t.Fatalf("ubigeo inexistente: %v", campos)
	}
	if len(m.ests) != 2 || len(m.eventos) != 1 {
		t.Fatal("los rechazos no deben guardar ni publicar")
	}
}

func TestCrearEstablecimiento_SinEmpresa(t *testing.T) {
	ctx, m, s := entorno(t)
	m.empresa.ID = uuid.New()
	if _, err := s.CrearEstablecimiento(ctx, actor, datos("A", "A", "0001")); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
}

func TestModificarEstablecimiento(t *testing.T) {
	ctx, m, s := entorno(t)
	p := m.principal()
	a, _ := s.CrearEstablecimiento(ctx, actor, datos("A", "A", "0001"))

	// Mismo nombre propio: no es duplicado; código SUNAT editable (R174).
	d := datos("A", "A", "0005")
	e, err := s.ModificarEstablecimiento(ctx, actor, a.ID, 1, d)
	if err != nil || e.Version != 2 || e.CodigoSunat != "0005" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := s.ModificarEstablecimiento(ctx, actor, a.ID, 1, d); !errors.Is(err, dominio.ErrVersion) {
		t.Fatalf("versión vieja: %v", err)
	}
	if _, err := s.ModificarEstablecimiento(ctx, actor, uuid.New(), 1, d); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("inexistente: %v", err)
	}
	if campos := camposError(t, mustErr(s.ModificarEstablecimiento(ctx, actor, a.ID, 2, datos("Principal", "A", "0005")))); campos["nombre"] == nil {
		t.Fatalf("duplicado: %v", campos)
	}
	// El 0000 no cambia de código, pero puede heredar el domicilio.
	dp := datos("Principal", "P", "0001")
	dp.EsPuntoVenta = true
	if campos := camposError(t, mustErr(s.ModificarEstablecimiento(ctx, actor, p.ID, 1, dp))); campos["codigoSunat"] == nil {
		t.Fatalf("quitar 0000: %v", campos)
	}
	dp.CodigoSunat, dp.HeredaDomicilioFiscal, dp.Ubigeo = "0000", true, "inválido-ignorado"
	got, err := s.ModificarEstablecimiento(ctx, actor, p.ID, 1, dp)
	if err != nil || got.Direccion != m.empresa.DireccionFiscal {
		t.Fatalf("hereda: %+v %v", got, err)
	}
}

// ORG-R5 en PUT: quitar la función de punto de venta al último activo.
func TestModificarEstablecimiento_UltimoPuntoVenta(t *testing.T) {
	ctx, m, s := entorno(t)
	p := m.principal()
	d := datos("Principal", "P", "0000")
	d.EsPuntoVenta, d.EsAlmacen = false, true
	if campos := camposError(t, mustErr(s.ModificarEstablecimiento(ctx, actor, p.ID, 1, d))); campos["esPuntoVenta"] == nil {
		t.Fatalf("último PV: %v", campos)
	}
	otro := datos("Tienda", "T", "0001")
	otro.EsPuntoVenta = true
	if _, err := s.CrearEstablecimiento(ctx, actor, otro); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModificarEstablecimiento(ctx, actor, p.ID, 1, d); err != nil {
		t.Fatalf("con otro PV activo: %v", err)
	}
}

// ORG-R5 al desactivar; activar/desactivar idempotentes.
func TestCambiarEstadoEstablecimiento(t *testing.T) {
	ctx, m, s := entorno(t)
	p := m.principal()
	campos := camposError(t, s.CambiarEstadoEstablecimiento(ctx, actor, p.ID, false))
	if campos["activo"] == nil {
		t.Fatalf("último PV: %v", campos)
	}
	alm, _ := s.CrearEstablecimiento(ctx, actor, datos("Almacén", "A", "0001"))
	n := len(m.eventos)
	// Un almacén (no PV) se desactiva sin contar puntos de venta.
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, alm.ID, false); err != nil {
		t.Fatal(err)
	}
	if m.ests[alm.ID].Activo || m.ests[alm.ID].Version != 2 || len(m.eventos) != n+1 ||
		m.auditoria[len(m.auditoria)-1].Accion != aplicacion.AccionDesactivar {
		t.Fatalf("desactivar: %+v", m.ests[alm.ID])
	}
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, alm.ID, false); err != nil || len(m.eventos) != n+1 || m.ests[alm.ID].Version != 2 {
		t.Fatalf("repetir desactivar: %v, %d eventos", err, len(m.eventos))
	}
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, alm.ID, true); err != nil || !m.ests[alm.ID].Activo ||
		m.auditoria[len(m.auditoria)-1].Accion != aplicacion.AccionActivar {
		t.Fatalf("activar: %v", err)
	}
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, uuid.New(), true); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("inexistente: %v", err)
	}
	m.empresa.ID = uuid.New()
	if err := s.CambiarEstadoEstablecimiento(ctx, actor, alm.ID, true); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("sin empresa: %v", err)
	}
}

func TestErrValidacion(t *testing.T) {
	err := dominio.Validacion("x", "y")
	if err.Error() != "datos inválidos: x" {
		t.Fatal(err)
	}
}
