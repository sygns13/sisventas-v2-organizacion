// Integración del gRPC interno (03-organizacion T7, design §3.2): bufconn →
// interceptor de libs-go/auth → aplicación → PostgreSQL (RLS), con tokens
// del IdP falso (cuenta de servicio aceptada; usuario, platform-admin y
// servicio sin permiso rechazados) y un consumidor de prueba que reconstruye
// la réplica de un tenant solo con su OrganizacionSnapshot.
package integracion_test

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	grpcapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc"
	pb "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc/pb/sv/organizacion/v1"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// Usuarios sembrados en el tenant A (sub del IdP).
var (
	subVendedorA = uuid.MustParse("0193a1c0-0000-7000-8000-4000000000a1")
	subOwnerA    = uuid.MustParse("0193a1c0-0000-7000-8000-4000000000a2")
)

// clienteGRPC levanta el servidor gRPC real sobre bufconn (mismo verificador
// y política que el servicio) y siembra usuarios en A: un vendedor con el
// establecimiento 0000, un owner con todos y un alta PENDIENTE_IDP (no
// existe en el IdP: no sale en el estado).
func clienteGRPC(t *testing.T, a *api) pb.OrganizacionServiceClient {
	t.Helper()
	a.exec(t, `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, todos_establecimientos, estado, version)
	           VALUES ($1, $3, 'v@a.pe', 'Vera', 'Ríos', ARRAY['vendedor','cajero'], false, 'ACTIVO', 2),
	                  ($2, $3, 'o@a.pe', 'Omar', 'Paz', ARRAY['empresa-owner'], true, 'INVITADO', 1),
	                  ('op-1', $3, 'p@a.pe', 'Pepe', 'Luna', ARRAY['vendedor'], false, 'PENDIENTE_IDP', 1)`,
		subVendedorA.String(), subOwnerA.String(), testkit.TenantA)
	a.exec(t, `INSERT INTO usuario_establecimientos (tenant_id, usuario_id, establecimiento_id) VALUES ($1, $2, $3)`,
		testkit.TenantA, subVendedorA.String(), principal(testkit.TenantA))
	a.exec(t, `UPDATE empresas SET version = 3, version_modulos = 2 WHERE id = $1`, testkit.TenantA)

	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	srv := grpcapi.NuevoServidor(v, aplicacion.NuevoServicio(pg.NuevoRepositorio(a.app), a.identidad))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewOrganizacionServiceClient(cc)
}

func conToken(ctx context.Context, tok string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
}

func (a *api) servicio(azp string) string { return a.idp.Firmar(a.idp.Servicio(azp)) }

func TestGRPC_ObtenerEstadoTenant(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	ctx := conToken(t.Context(), a.servicio("svc-facturacion"))

	res, err := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: testkit.TenantA.String()})
	if err != nil {
		t.Fatal(err)
	}
	e := res.GetEstado()
	if e.GetEmpresa().GetId() != testkit.TenantA.String() || e.GetEmpresa().GetRuc() != "20100000001" ||
		e.GetEmpresa().GetEstado() != pb.EstadoEmpresa_ESTADO_EMPRESA_ACTIVA || e.GetEmpresa().GetVersion() != 3 {
		t.Fatalf("empresa %v", e.GetEmpresa())
	}
	if len(e.GetEstablecimientos()) != 1 || e.GetEstablecimientos()[0].GetCodigoSunat() != "0000" {
		t.Fatalf("establecimientos %v", e.GetEstablecimientos())
	}
	if len(e.GetTasas()) != 1 || e.GetTasas()[0].GetPorcentaje() != "18.00" || e.GetTasas()[0].GetVigenteDesde() != "2020-01-01" ||
		e.GetTasas()[0].VigenteHasta != nil {
		t.Fatalf("tasas %v", e.GetTasas())
	}
	if m := e.GetModulos(); len(m.GetHabilitados()) != 5 || !m.GetHabilitados()["CAJA"] || m.GetVersion() != 2 {
		t.Fatalf("módulos %v", m)
	}
	if p := e.GetPreferencias(); p.GetImpresionFormato() != pb.FormatoImpresion_FORMATO_IMPRESION_TICKET_80MM || !p.GetMfaObligatorioAdmins() {
		t.Fatalf("preferencias %v", p)
	}
	us := e.GetUsuarios()
	if len(us) != 2 || us[0].GetId() != subVendedorA.String() || us[1].GetId() != subOwnerA.String() {
		t.Fatalf("usuarios (sin el PENDIENTE_IDP) %v", us)
	}
	if !slices.Equal(us[0].GetRoles(), []string{"vendedor", "cajero"}) || us[0].GetEstado() != pb.EstadoUsuario_ESTADO_USUARIO_ACTIVO ||
		!slices.Equal(us[0].GetEstablecimientoIds(), []string{principal(testkit.TenantA).String()}) || us[0].GetVersion() != 2 {
		t.Fatalf("vendedor %v", us[0])
	}
	if !us[1].GetTodosEstablecimientos() || len(us[1].GetEstablecimientoIds()) != 0 || us[1].GetEstado() != pb.EstadoUsuario_ESTADO_USUARIO_INVITADO {
		t.Fatalf("owner %v", us[1])
	}

	// El tenant B no ve los usuarios de A (RLS con el tenant de la petición).
	resB, err := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: testkit.TenantB.String()})
	if err != nil || resB.GetEstado().GetEmpresa().GetId() != testkit.TenantB.String() || len(resB.GetEstado().GetUsuarios()) != 0 {
		t.Fatalf("B: %v %v", err, resB)
	}
	for tid, code := range map[string]codes.Code{uuid.NewString(): codes.NotFound, "no-uuid": codes.InvalidArgument, "": codes.InvalidArgument} {
		if _, err := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: tid}); status.Code(err) != code {
			t.Errorf("tenant %q: %v, se esperaba %v", tid, err, code)
		}
	}
}

// Kit de seguridad (02 T5) sobre cada RPC: solo cuentas de servicio con el
// permiso; un token de usuario (aun owner del tenant pedido) → PermissionDenied.
func TestGRPC_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	estado := func(ctx context.Context) error {
		_, err := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: testkit.TenantA.String()})
		return err
	}
	snapshotA := func(ctx context.Context) error {
		_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{testkit.TenantA.String()}})
		return err
	}
	snapshotsTodos := func(ctx context.Context) error {
		_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{})
		return err
	}
	for nombre, s := range map[string]authkit.Suite{
		"ObtenerEstadoTenant": {Llamar: authkit.LlamadaGRPC(estado), Valido: a.idp.Servicio("svc-facturacion"), SinPermiso: a.idp.Servicio("svc-ventas")},
		"SolicitarSnapshots":  {Llamar: authkit.LlamadaGRPC(snapshotA), Valido: a.idp.Servicio("svc-facturacion"), SinPermiso: a.idp.Servicio("svc-ventas")},
		// Sin tenants (= todos): solo svc-migracion.
		"SolicitarSnapshots_todos": {Llamar: authkit.LlamadaGRPC(snapshotsTodos), Valido: a.idp.Servicio("svc-migracion"), SinPermiso: a.idp.Servicio("svc-facturacion")},
	} {
		t.Run(nombre, func(t *testing.T) {
			s.IdP = a.idp
			s.Ejecutar(t)
		})
	}
	// Compras pide las de una empresa (08-compras T2), nunca las de todas.
	compras := conToken(t.Context(), a.idp.Firmar(a.idp.Servicio("svc-compras")))
	if err := snapshotA(compras); err != nil {
		t.Errorf("svc-compras: %v", err)
	}
	if err := snapshotsTodos(compras); status.Code(err) != codes.PermissionDenied {
		t.Errorf("svc-compras, todas las empresas: %v, se esperaba PermissionDenied", err)
	}
	usuario := a.idp.Firmar(a.idp.Usuario(testkit.TenantA, "empresa-owner"))
	for nombre, llamar := range map[string]func(context.Context) error{"estado": estado, "snapshot": snapshotA, "todos": snapshotsTodos} {
		if err := llamar(conToken(t.Context(), usuario)); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s con token de usuario: %v, se esperaba PermissionDenied", nombre, err)
		}
	}
}

// --- Consumidor de prueba: réplica reconstruida solo con el snapshot ---

// replica: lo que guardaría la réplica de otro servicio (ADR-015), con los
// campos del contrato.
type replica struct {
	Version          int
	Empresa          map[string]any
	Establecimientos map[string]map[string]any
	Tasas            map[string]map[string]any
	Modulos          map[string]any
	Preferencias     map[string]any
	Usuarios         map[string]map[string]any
}

// aplicar consume un OrganizacionSnapshot: descarta uno más viejo que el que
// ya tiene (estado completo + version, design §5).
func (r *replica) aplicar(t *testing.T, payload []byte) {
	t.Helper()
	var ev eventos.Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != aplicacion.TipoOrganizacionSnapshot || int(ev.AggregateVersion) < r.Version {
		return
	}
	var d struct {
		Empresa          map[string]any   `json:"empresa"`
		Establecimientos []map[string]any `json:"establecimientos"`
		Tasas            []map[string]any `json:"tasas"`
		Modulos          map[string]any   `json:"modulos"`
		Preferencias     map[string]any   `json:"preferencias"`
		Usuarios         []map[string]any `json:"usuarios"`
	}
	if err := ev.Decode(&d); err != nil {
		t.Fatal(err)
	}
	*r = replica{Version: int(ev.AggregateVersion), Empresa: d.Empresa, Modulos: d.Modulos, Preferencias: d.Preferencias,
		Establecimientos: porID(d.Establecimientos, "id"), Tasas: porID(d.Tasas, "id"), Usuarios: porID(d.Usuarios, "usuarioId")}
}

func porID(filas []map[string]any, clave string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, f := range filas {
		out[f[clave].(string)] = f
	}
	return out
}

// deGRPC arma la misma réplica desde ObtenerEstadoTenant (la referencia).
func deGRPC(e *pb.EstadoTenant) replica {
	emp := e.GetEmpresa()
	r := replica{
		Version: int(emp.GetVersion()),
		Empresa: map[string]any{"id": emp.GetId(), "ruc": emp.GetRuc(), "razonSocial": emp.GetRazonSocial(),
			"nombreComercial": opcional(emp.NombreComercial), "direccionFiscal": emp.GetDireccionFiscal(), "ubigeo": emp.GetUbigeo(),
			"telefono": opcional(emp.Telefono), "email": opcional(emp.Email), "estado": "ACTIVA", "version": float64(emp.GetVersion())},
		Modulos: map[string]any{"inventario": e.GetModulos().GetHabilitados()["INVENTARIO"], "caja": e.GetModulos().GetHabilitados()["CAJA"],
			"compras": e.GetModulos().GetHabilitados()["COMPRAS"], "promociones": e.GetModulos().GetHabilitados()["PROMOCIONES"],
			"facturacionElectronica": e.GetModulos().GetHabilitados()["FACTURACION_ELECTRONICA"], "version": float64(e.GetModulos().GetVersion())},
		Preferencias: map[string]any{"impresionCopias": float64(e.GetPreferencias().GetImpresionCopias()),
			"impresionVistaPrevia": e.GetPreferencias().GetImpresionVistaPrevia(), "impresionFormato": "TICKET_80MM",
			"mfaObligatorioAdmins": e.GetPreferencias().GetMfaObligatorioAdmins(),
			"monedaPredeterminada": e.GetPreferencias().GetMonedaPredeterminada(), "version": float64(e.GetPreferencias().GetVersion())},
		Establecimientos: map[string]map[string]any{}, Tasas: map[string]map[string]any{}, Usuarios: map[string]map[string]any{},
	}
	for _, s := range e.GetEstablecimientos() {
		r.Establecimientos[s.GetId()] = map[string]any{"id": s.GetId(), "nombre": s.GetNombre(), "codigo": s.GetCodigo(),
			"codigoSunat": s.GetCodigoSunat(), "esPuntoVenta": s.GetEsPuntoVenta(), "esAlmacen": s.GetEsAlmacen(),
			"direccion": s.GetDireccion(), "ubigeo": s.GetUbigeo(), "heredaDomicilioFiscal": s.GetHeredaDomicilioFiscal(),
			"activo": s.GetActivo(), "version": float64(s.GetVersion())}
	}
	for _, x := range e.GetTasas() {
		r.Tasas[x.GetId()] = map[string]any{"id": x.GetId(), "codigoTributo": x.GetCodigoTributo(), "nombre": x.GetNombre(),
			"porcentaje": x.GetPorcentaje(), "vigenteDesde": x.GetVigenteDesde(), "vigenteHasta": opcional(x.VigenteHasta),
			"predeterminada": x.GetPredeterminada(), "version": float64(x.GetVersion())}
	}
	for _, u := range e.GetUsuarios() {
		r.Usuarios[u.GetId()] = map[string]any{"usuarioId": u.GetId(), "nombres": u.GetNombres(), "apellidos": u.GetApellidos(),
			"roles": aAny(u.GetRoles()), "todosEstablecimientos": u.GetTodosEstablecimientos(),
			"establecimientoIds": aAny(u.GetEstablecimientoIds()), "estado": pb.EstadoUsuario_name[int32(u.GetEstado())][len("ESTADO_USUARIO_"):],
			"version": float64(u.GetVersion())}
	}
	return r
}

func opcional(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func aAny(v []string) []any {
	out := make([]any, 0, len(v))
	for _, s := range v {
		out = append(out, s)
	}
	return out
}

func (a *api) snapshotsDe(t *testing.T, tid uuid.UUID) [][]byte {
	t.Helper()
	filas, err := a.relay.Query(t.Context(), `SELECT payload FROM outbox WHERE tipo = $1 AND tenant_id = $2 ORDER BY creado_en, id`,
		aplicacion.TipoOrganizacionSnapshot, tid)
	if err != nil {
		t.Fatal(err)
	}
	defer filas.Close()
	var out [][]byte
	for filas.Next() {
		var p []byte
		if err := filas.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// Terminado cuando (T7): un consumidor de prueba reconstruye la réplica de
// un tenant solo con el snapshot. Los eventos validan contra el JSON Schema
// (verificarEventos).
func TestGRPC_SnapshotReconstruyeLaReplica(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)

	res, err := c.SolicitarSnapshots(conToken(t.Context(), a.servicio("svc-migracion")), &pb.SolicitarSnapshotsRequest{})
	if err != nil || res.GetEventosEncolados() != 2 {
		t.Fatalf("todos: %v %v", err, res)
	}
	fac := conToken(t.Context(), a.servicio("svc-facturacion"))
	if res, err := c.SolicitarSnapshots(fac, &pb.SolicitarSnapshotsRequest{TenantIds: []string{testkit.TenantA.String()}}); err != nil || res.GetEventosEncolados() != 1 {
		t.Fatalf("A: %v %v", err, res)
	}
	if _, err := c.SolicitarSnapshots(fac, &pb.SolicitarSnapshotsRequest{TenantIds: []string{uuid.NewString()}}); status.Code(err) != codes.NotFound {
		t.Fatalf("tenant inexistente: %v", err)
	}

	for _, tid := range []uuid.UUID{testkit.TenantA, testkit.TenantB} {
		snaps := a.snapshotsDe(t, tid)
		if want := map[uuid.UUID]int{testkit.TenantA: 2, testkit.TenantB: 1}[tid]; len(snaps) != want {
			t.Fatalf("%s: %d snapshots, se esperaban %d", tid, len(snaps), want)
		}
		var r replica
		for _, p := range snaps {
			r.aplicar(t, p)
		}
		ref, err := c.ObtenerEstadoTenant(fac, &pb.ObtenerEstadoTenantRequest{TenantId: tid.String()})
		if err != nil {
			t.Fatal(err)
		}
		if want := deGRPC(ref.GetEstado()); !reflect.DeepEqual(r, want) {
			t.Fatalf("%s: réplica del snapshot distinta del estado gRPC\nréplica %#v\ngRPC    %#v", tid, r, want)
		}
	}
	var sobre struct {
		Subject          string `json:"subject"`
		AggregateVersion int    `json:"aggregateversion"`
	}
	_ = json.Unmarshal(a.snapshotsDe(t, testkit.TenantA)[0], &sobre)
	if sobre.Subject != testkit.TenantA.String() || sobre.AggregateVersion != 3 {
		t.Fatalf("sobre: subject = tenant, aggregateversion = versión de la empresa: %+v", sobre)
	}
}
