package grpcapi

import (
	"context"
	"errors"
	"net"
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
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	pb "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc/pb/sv/organizacion/v1"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// org: doble de los casos de uso.
type org struct {
	err      error
	tenant   uuid.UUID
	tenants  []uuid.UUID
	estadoEn aplicacion.EstadoTenant
}

func (o *org) ObtenerEstadoTenant(ctx context.Context) (aplicacion.EstadoTenant, error) {
	o.tenant, _ = tenant.From(ctx)
	return o.estadoEn, o.err
}

func (o *org) SolicitarSnapshots(_ context.Context, ts []uuid.UUID) (int, error) {
	o.tenants = ts
	return len(ts), o.err
}

func cliente(t *testing.T, o Organizacion) (pb.OrganizacionServiceClient, *authkit.IdP) {
	t.Helper()
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	s := NuevoServidor(v, o)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewOrganizacionServiceClient(cc), idp
}

func TestObtenerEstadoTenant(t *testing.T) {
	tid := uuid.New()
	o := &org{estadoEn: aplicacion.EstadoTenant{
		Empresa:      dominio.Empresa{ID: tid, RUC: "20123456789", Estado: dominio.EmpresaSuspendida, Version: 2},
		Modulos:      dominio.Modulos{EstadoModulos: dominio.EstadoModulos{Caja: true}, Version: 3},
		Preferencias: dominio.Preferencias{DatosPreferencias: dominio.DatosPreferencias{ImpresionFormato: "A4", MonedaPredeterminada: "PEN"}, Version: 1},
		Usuarios: []dominio.UsuarioEmpresa{{ID: uuid.NewString(), Roles: []string{dominio.RolCajero}, Estado: dominio.EstadoInactivo,
			Establecimientos: dominio.Asignacion{IDs: []uuid.UUID{tid}}, Version: 4}},
	}}
	c, idp := cliente(t, o)
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+idp.Firmar(idp.Servicio("svc-facturacion")))
	res, err := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: tid.String()})
	if err != nil {
		t.Fatal(err)
	}
	e := res.GetEstado()
	if o.tenant != tid || e.GetEmpresa().GetEstado() != pb.EstadoEmpresa_ESTADO_EMPRESA_SUSPENDIDA ||
		e.GetPreferencias().GetImpresionFormato() != pb.FormatoImpresion_FORMATO_IMPRESION_A4 ||
		!e.GetModulos().GetHabilitados()["CAJA"] || e.GetModulos().GetHabilitados()["INVENTARIO"] || len(e.GetModulos().GetHabilitados()) != 5 ||
		e.GetUsuarios()[0].GetEstado() != pb.EstadoUsuario_ESTADO_USUARIO_INACTIVO || e.GetUsuarios()[0].GetEstablecimientoIds()[0] != tid.String() {
		t.Fatalf("estado %v (tenant del contexto %s)", e, o.tenant)
	}
	for err, code := range map[error]codes.Code{
		dominio.ErrNoEncontrado:  codes.NotFound,
		context.DeadlineExceeded: codes.DeadlineExceeded,
		context.Canceled:         codes.Canceled,
		errors.New("BD caída"):   codes.Internal,
	} {
		o.err = err
		if _, got := c.ObtenerEstadoTenant(ctx, &pb.ObtenerEstadoTenantRequest{TenantId: tid.String()}); status.Code(got) != code {
			t.Errorf("%v → %v, se esperaba %v", err, got, code)
		}
	}
}

func TestSolicitarSnapshots(t *testing.T) {
	o := &org{}
	c, idp := cliente(t, o)
	mig := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+idp.Firmar(idp.Servicio("svc-migracion")))
	a, b := uuid.New(), uuid.New()
	res, err := c.SolicitarSnapshots(mig, &pb.SolicitarSnapshotsRequest{TenantIds: []string{a.String(), b.String()}})
	if err != nil || res.GetEventosEncolados() != 2 || o.tenants[0] != a || o.tenants[1] != b {
		t.Fatalf("%v %v %v", err, res, o.tenants)
	}
	if _, err := c.SolicitarSnapshots(mig, &pb.SolicitarSnapshotsRequest{TenantIds: []string{"x"}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("tenant inválido: %v", err)
	}
	if _, err := c.SolicitarSnapshots(mig, &pb.SolicitarSnapshotsRequest{TenantIds: []string{uuid.Nil.String()}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("tenant nulo: %v", err)
	}
}

func TestEnumsDesconocidos(t *testing.T) {
	if estadoEmpresa("X") != pb.EstadoEmpresa_ESTADO_EMPRESA_UNSPECIFIED || formato("X") != pb.FormatoImpresion_FORMATO_IMPRESION_UNSPECIFIED ||
		estadoUsuario("X") != pb.EstadoUsuario_ESTADO_USUARIO_UNSPECIFIED {
		t.Fatal("un valor desconocido → UNSPECIFIED")
	}
	for _, e := range []string{dominio.EstadoPendienteIdP, dominio.EstadoInvitado, dominio.EstadoActivo, dominio.EstadoInactivo, dominio.EstadoFallido} {
		if estadoUsuario(e) == pb.EstadoUsuario_ESTADO_USUARIO_UNSPECIFIED {
			t.Errorf("%s sin enum", e)
		}
	}
}
