// Package grpcapi expone el gRPC interno de Organización (design §3.2;
// contratos/proto/sv/organizacion/v1, stubs en pb/): ObtenerEstadoTenant y
// SolicitarSnapshots, solo para cuentas de servicio autorizadas (02 design
// §2; ADR-019). No pasa por Traefik: escucha en la red interna (sv-internal)
// sin TLS ni puerto publicado (ADR-019 punto 4).
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	pb "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc/pb/sv/organizacion/v1"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// Organizacion: casos de uso que expone el gRPC (aplicacion.Servicio).
type Organizacion interface {
	ObtenerEstadoTenant(ctx context.Context) (aplicacion.EstadoTenant, error)
	SolicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error)
}

// NuevoServidor crea el servidor gRPC con el interceptor de libs-go/auth
// (JWT obligatorio en el metadato authorization) y trazas/métricas OTel, y
// registra OrganizacionService.
func NuevoServidor(v auth.Verifier, org Organizacion, opts ...grpc.ServerOption) *grpc.Server {
	opts = append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(auth.UnaryServerInterceptor(v)),
		grpc.ChainStreamInterceptor(auth.StreamServerInterceptor(v)),
	}, opts...)
	s := grpc.NewServer(opts...)
	pb.RegisterOrganizacionServiceServer(s, &servicio{org: org})
	return s
}

type servicio struct {
	pb.UnimplementedOrganizacionServiceServer
	org Organizacion
}

// autorizar: solo cuentas de servicio (un token de usuario nunca elige el
// tenant, IDN-R2) con los permisos de su azp (politica.yaml).
func autorizar(ctx context.Context, perms ...string) error {
	if p, ok := auth.FromContext(ctx); !ok || !p.Servicio {
		return status.Error(codes.PermissionDenied, "solo cuentas de servicio")
	}
	return auth.AutorizarGRPC(ctx, perms...)
}

func (s *servicio) ObtenerEstadoTenant(ctx context.Context, req *pb.ObtenerEstadoTenantRequest) (*pb.ObtenerEstadoTenantResponse, error) {
	if err := autorizar(ctx, permisos.LeerEstado); err != nil {
		return nil, err
	}
	tid, err := tenantID(req.GetTenantId())
	if err != nil {
		return nil, err
	}
	ctx, err = auth.ConTenantDeServicio(ctx, tid)
	if err != nil {
		return nil, auth.StatusGRPC(err)
	}
	e, err := s.org.ObtenerEstadoTenant(ctx)
	if err != nil {
		return nil, estado(ctx, err)
	}
	return &pb.ObtenerEstadoTenantResponse{Estado: aProto(e)}, nil
}

func (s *servicio) SolicitarSnapshots(ctx context.Context, req *pb.SolicitarSnapshotsRequest) (*pb.SolicitarSnapshotsResponse, error) {
	perms := []string{permisos.Snapshots}
	if len(req.GetTenantIds()) == 0 {
		perms = append(perms, permisos.SnapshotsTodos)
	}
	if err := autorizar(ctx, perms...); err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(req.GetTenantIds()))
	for _, t := range req.GetTenantIds() {
		id, err := tenantID(t)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	n, err := s.org.SolicitarSnapshots(ctx, ids)
	if err != nil {
		return nil, estado(ctx, err)
	}
	return &pb.SolicitarSnapshotsResponse{EventosEncolados: int32(n)}, nil //nolint:gosec // G115: tenants << 2^31
}

func tenantID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "tenant_id debe ser un UUID")
	}
	return id, nil
}

// estado traduce un error del caso de uso a un status de gRPC.
func estado(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
		return status.Error(codes.NotFound, "tenant no encontrado")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "plazo vencido")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "cancelado")
	}
	slog.ErrorContext(ctx, "error en el gRPC", slog.Any("error", err))
	return status.Error(codes.Internal, "error interno")
}
