// Servicio organizacion (generado desde plataforma/templates/go-service).
//
// Wiring: config → obs → verificador JWT (libs-go/auth, JWKS del IdP) →
// Admin API del IdP (svc-organizacion) y SMTP de avisos →
// migraciones (rol _owner: esquema + catálogos) → pools _app y _relay →
// conexión NATS del relay → HTTP (REST + subgrafo GraphQL en /graphql, T8) +
// gRPC interno (T7) + relay del outbox +
// reconciliador con el IdP (design §6.4), hasta SIGINT/SIGTERM.
// Organización no consume eventos en esta entrega (design §5): sin
// conexión de consumidores (R86 aplica cuando los haya).
//
//	organizacion          sirve
//	organizacion salud    GET /health/ready local (healthcheck del contenedor distroless)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/config"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/obs"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/correo"
	graphqlapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/graphql"
	grpcapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc"
	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
	"github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"
	"github.com/sygns13/sisventas-v2-organizacion/migrations"
)

const nombre = "organizacion"

// Config del servicio (prefijo SV; 01-plataforma design §9). La del
// verificador JWT se lee aparte con el prefijo SV_IDP (auth.Config).
type Config struct {
	HTTP httpx.Config
	NATS eventos.Config

	Env      string `env:"ENV" default:"local"`
	DSNApp   string `env:"PG_DSN_APP" required:"true"`   // rol organizacion_app (RLS)
	DSNOwner string `env:"PG_DSN_OWNER" required:"true"` // rol organizacion_owner (migraciones)
	DSNRelay string `env:"PG_DSN_RELAY" required:"true"` // rol organizacion_relay (outbox)

	// gRPC interno (design §3.2): solo en sv-internal, sin Traefik ni puerto publicado.
	GRPCAddr string `env:"GRPC_ADDR" default:":9090"`
	// Ciclo del reconciliador con el IdP (design §6.4, §7).
	ReconciliarCada time.Duration `env:"RECONCILIAR_CADA" default:"15m"`

	MigrarTimeout time.Duration `env:"MIGRAR_TIMEOUT" default:"2m"`
	ApagadoGracia time.Duration `env:"APAGADO_GRACIA" default:"10s"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "salud" {
		os.Exit(salud())
	}
	if err := run(); err != nil {
		slog.Error("terminó con error", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdown, err := obs.Setup(ctx, nombre)
	if err != nil {
		return err
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(sctx)
	}()

	cfg, err := config.Load[Config]("SV")
	if err != nil {
		return err
	}
	// JWT validado en el servicio aunque venga por Traefik (ADR-019, H-IDN-03),
	// con la política rol → permisos del servicio (internal/permisos).
	cfgIdP, err := config.Load[auth.Config]("SV_IDP")
	if err != nil {
		return err
	}
	cfgIdP.Politica = permisos.Politica()
	verificador, err := auth.NewVerifier(ctx, cfgIdP)
	if err != nil {
		return err
	}
	// Admin API de Keycloak (design §4, ORG-NF2) y correo de aviso (R58).
	cfgKC, err := config.Load[keycloak.Config]("SV_KC")
	if err != nil {
		return err
	}
	idp, err := keycloak.Nuevo(cfgKC)
	if err != nil {
		return err
	}
	cfgSMTP, err := config.Load[correo.Config]("SV_SMTP")
	if err != nil {
		return err
	}
	avisos, err := correo.Nuevo(cfgSMTP, cfgKC.RedirectURI)
	if err != nil {
		return err
	}

	mctx, cancel := context.WithTimeout(ctx, cfg.MigrarTimeout)
	err = datos.Migrate(mctx, cfg.DSNOwner, migrations.FS)
	cancel()
	if err != nil {
		return err
	}

	poolApp, err := datos.Open(ctx, cfg.DSNApp)
	if err != nil {
		return err
	}
	defer poolApp.Close()
	poolRelay, err := datos.Open(ctx, cfg.DSNRelay)
	if err != nil {
		return err
	}
	defer poolRelay.Close()

	ncRelay, jsRelay, err := eventos.Connect(nombre+"-relay", cfg.NATS)
	if err != nil {
		return err
	}
	defer func() { _ = ncRelay.Drain() }()

	repo := pg.NuevoRepositorio(poolApp)
	servicio := aplicacion.NuevoServicio(repo, idp, aplicacion.ConNotificador(avisos))
	reco, err := reconciliador.Nuevo(servicio, repo.ConBloqueo)
	if err != nil {
		return err
	}
	cfg.HTTP.Checks = []httpx.Check{datos.Check(poolApp), eventos.Check(ncRelay), auth.Check(verificador)}
	srv := httpx.NewServer(cfg.HTTP, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(verificador),
		Idempotencia:  idem.Middleware(poolApp, idem.Opciones{}),
		Organizacion:  servicio,
		GraphQL:       graphqlapi.Handler(aplicacion.NuevasConsultas(pg.NuevoLector(poolApp))),
	}))
	srvGRPC := grpcapi.NuevoServidor(verificador, servicio)
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("gRPC: %w", err)
	}

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		slog.InfoContext(gctx, "escuchando", slog.String("addr", srv.Addr))
		return httpx.Run(gctx, srv, cfg.ApagadoGracia)
	})
	g.Go(func() error {
		slog.InfoContext(gctx, "gRPC escuchando", slog.String("addr", cfg.GRPCAddr))
		return srvGRPC.Serve(lis)
	})
	g.Go(func() error {
		<-gctx.Done()
		apagarGRPC(srvGRPC, cfg.ApagadoGracia)
		return nil
	})
	g.Go(func() error { return eventos.RunRelay(gctx, poolRelay, jsRelay, eventos.RelayOpts{}) })
	g.Go(func() error { return reco.Ejecutar(gctx, cfg.ReconciliarCada) })
	return g.Wait()
}

// apagarGRPC termina las llamadas en curso; pasada la gracia, corta.
func apagarGRPC(s interface {
	GracefulStop()
	Stop()
}, gracia time.Duration) {
	hecho := make(chan struct{})
	go func() { s.GracefulStop(); close(hecho) }()
	select {
	case <-hecho:
	case <-time.After(gracia):
		s.Stop()
	}
}

// salud consulta /health/ready del propio proceso; 0 si responde 200.
func salud() int {
	addr := os.Getenv("SV_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	_, puerto, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "SV_HTTP_ADDR inválido:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	//nolint:gosec // G704: URL fija de loopback; solo el puerto sale de SV_HTTP_ADDR.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+net.JoinHostPort("127.0.0.1", puerto)+"/health/ready", nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: ídem
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "estado", res.StatusCode)
		return 1
	}
	return 0
}
