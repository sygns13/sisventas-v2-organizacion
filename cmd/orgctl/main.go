// Comando orgctl: operación de Organización por fuera de la API (design §1).
// T7: usuarios reconciliar (design §6.4); T9 agrega empresa crear.
//
//	orgctl usuarios reconciliar [-tenant <uuid>]...
//
// Corre un ciclo del reconciliador con la misma configuración del servicio
// (SV_PG_DSN_APP, SV_KC_*), dentro de su contenedor:
//
//	docker compose exec organizacion /orgctl usuarios reconciliar
//
// La sesión platform-admin de R153 llega con T9 (decisión de T7). Toma el
// mismo bloqueo que la tarea periódica: si está corriendo, termina con 2.
// Salida: 0 sin errores (las diferencias sin resolver se listan), 1 error,
// 2 bloqueo ocupado.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/config"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/obs"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"
)

const uso = `uso: orgctl usuarios reconciliar [-tenant <uuid>]...`

// Config de orgctl (prefijo SV, como el servicio).
type Config struct {
	DSNApp string `env:"PG_DSN_APP" required:"true"` // rol organizacion_app (RLS)
}

func main() {
	os.Exit(ejecutar(os.Args[1:], os.Stdout, os.Stderr))
}

func ejecutar(args []string, out, errOut io.Writer) int {
	if len(args) < 2 || args[0] != "usuarios" || args[1] != "reconciliar" {
		_, _ = fmt.Fprintln(errOut, uso)
		return 1
	}
	var tenants tenantsFlag
	fs := flag.NewFlagSet("orgctl usuarios reconciliar", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Var(&tenants, "tenant", "tenant a reconciliar (repetible; sin él, todos)")
	if err := fs.Parse(args[2:]); err != nil {
		return 1
	}
	rep, ok, err := reconciliar(tenants)
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(errOut, "error:", err)
		return 1
	case !ok:
		_, _ = fmt.Fprintln(errOut, "otra réplica está reconciliando; reintentar más tarde")
		return 2
	}
	if err := imprimir(out, rep); err != nil {
		return 1
	}
	return 0
}

func reconciliar(tenants []uuid.UUID) (aplicacion.Reporte, bool, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := obs.Setup(ctx, "orgctl")
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(sctx)
	}()
	cfg, err := config.Load[Config]("SV")
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	cfgKC, err := config.Load[keycloak.Config]("SV_KC")
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	idp, err := keycloak.Nuevo(cfgKC)
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	pool, err := datos.Open(ctx, cfg.DSNApp)
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	defer pool.Close()
	repo := pg.NuevoRepositorio(pool)
	r, err := reconciliador.Nuevo(aplicacion.NuevoServicio(repo, idp), repo.ConBloqueo)
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	slog.DebugContext(ctx, "orgctl usuarios reconciliar", slog.Int("tenants", len(tenants)))
	return r.Ciclo(ctx, tenants)
}

func imprimir(out io.Writer, rep aplicacion.Reporte) error {
	var b strings.Builder
	fmt.Fprintf(&b, "tenants: %d\nusuarios corregidos: %d\n", rep.Tenants, rep.Usuarios)
	for _, campo := range []string{"roles", "estado", "email", aplicacion.AltaFallida} {
		if n := rep.Corregidos[campo]; n > 0 {
			fmt.Fprintf(&b, "  %s: %d\n", campo, n)
		}
	}
	fmt.Fprintf(&b, "sin resolver: %d\n", len(rep.SinResolver))
	for _, d := range rep.SinResolver {
		fmt.Fprintf(&b, "  tenant=%s usuario=%s tipo=%s %s\n", d.Tenant, d.Usuario, d.Tipo, d.Detalle)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

type tenantsFlag []uuid.UUID

func (t *tenantsFlag) String() string { return fmt.Sprint([]uuid.UUID(*t)) }

func (t *tenantsFlag) Set(s string) error {
	id, err := uuid.Parse(s)
	if err != nil {
		return fmt.Errorf("tenant %q: %w", s, err)
	}
	*t = append(*t, id)
	return nil
}
