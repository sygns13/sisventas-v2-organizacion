// Comando orgctl: operación de Organización por fuera de la API (design §1).
//
//	orgctl empresa crear --ruc … --razon-social … --direccion … --ubigeo …
//	    --dueno-email … --dueno-nombres … --dueno-apellidos … [--nombre-comercial …] [--telefono …] [--email …]
//	orgctl usuarios reconciliar [-tenant <uuid>]...
//	orgctl snapshots solicitar [-tenant <uuid>]...
//
// Todos piden primero la sesión de un platform-admin (R153) por device grant
// con el cliente sv-orgctl (internal/sesion, R235): orgctl muestra la URL y
// el código, el operador inicia sesión con TOTP en su navegador.
//
// empresa crear (H-ORG-02, design §6.1) corre como job del compose con el
// rol organizacion_plataforma (SV_PG_DSN_PLATAFORMA) y svc-organizacion
// (SV_KC_*), en sv-internal (R236):
//
//	docker compose run --rm orgctl empresa crear …   (task -d ../plataforma orgctl -- empresa crear …)
//
// Es idempotente por RUC y reanudable (altas_empresa). Salida: 0 alta
// completa (o ya existía), 1 error, 2 otra ejecución tiene el bloqueo del
// RUC, 3 datos inválidos.
//
// usuarios reconciliar corre un ciclo del reconciliador con la configuración
// del servicio (SV_PG_DSN_APP, SV_KC_*), dentro de su contenedor:
//
//	docker exec -it sisventas-v2-organizacion-1 /orgctl usuarios reconciliar   (task reconciliar)
//
// Toma el mismo bloqueo que la tarea periódica. Salida: 0 sin errores (las
// diferencias sin resolver se listan), 1 error, 2 bloqueo ocupado.
//
// snapshots solicitar (T11, R255) encola un OrganizacionSnapshot por tenant
// (los pedidos o, sin -tenant, todos) con el caso de uso del gRPC
// SolicitarSnapshots y la misma configuración, dentro del contenedor del
// servicio (el relay los publica):
//
//	docker exec -it sisventas-v2-organizacion-1 /orgctl snapshots solicitar -tenant <uuid>   (task snapshots)
//
// Salida: 0 encolados, 1 error, 3 tenant inexistente (no encola ninguno).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/config"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/obs"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/correo"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"
	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/reconciliador"
	"github.com/sygns13/sisventas-v2-organizacion/internal/sesion"
)

const uso = `uso:
  orgctl empresa crear --ruc <11 dígitos> --razon-social <texto> --direccion <texto> --ubigeo <6 dígitos>
      --dueno-email <email> --dueno-nombres <texto> --dueno-apellidos <texto>
      [--nombre-comercial <texto>] [--telefono <texto>] [--email <email>]
  orgctl usuarios reconciliar [-tenant <uuid>]...
  orgctl snapshots solicitar [-tenant <uuid>]...`

// Códigos de salida.
const (
	salidaOK       = 0
	salidaError    = 1
	salidaOcupado  = 2
	salidaInvalido = 3
)

// Config de reconciliar y snapshots (prefijo SV, como el servicio).
type Config struct {
	DSNApp string `env:"PG_DSN_APP" required:"true"` // rol organizacion_app (RLS)
}

// ConfigAlta de empresa crear (prefijo SV).
type ConfigAlta struct {
	DSNPlataforma string `env:"PG_DSN_PLATAFORMA" required:"true"` // rol organizacion_plataforma (BYPASSRLS, solo orgctl)
}

// entorno: lo que ejecutar necesita del exterior (sesión y casos de uso);
// las pruebas lo reemplazan.
type entorno struct {
	// autenticar abre la sesión platform-admin.
	autenticar func(ctx context.Context, out io.Writer) (auth.Principal, error)
	// alta y reconciliar corren el caso de uso con su configuración.
	alta        func(ctx context.Context, actor string, s dominio.SolicitudAlta) (aplicacion.ResultadoAlta, error)
	reconciliar func(ctx context.Context, tenants []uuid.UUID) (aplicacion.Reporte, bool, error)
	// snapshots encola un OrganizacionSnapshot por tenant (vacío = todos).
	snapshots func(ctx context.Context, tenants []uuid.UUID) (int, error)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := obs.Setup(ctx, "orgctl")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(salidaError)
	}
	codigo := ejecutar(ctx, os.Args[1:], os.Stdout, os.Stderr, entornoReal())
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = shutdown(sctx)
	cancel()
	os.Exit(codigo)
}

func ejecutar(ctx context.Context, args []string, out, errOut io.Writer, e entorno) int {
	switch {
	case len(args) >= 2 && args[0] == "empresa" && args[1] == "crear":
		return empresaCrear(ctx, args[2:], out, errOut, e)
	case len(args) >= 2 && args[0] == "usuarios" && args[1] == "reconciliar":
		return usuariosReconciliar(ctx, args[2:], out, errOut, e)
	case len(args) >= 2 && args[0] == "snapshots" && args[1] == "solicitar":
		return snapshotsSolicitar(ctx, args[2:], out, errOut, e)
	}
	_, _ = fmt.Fprintln(errOut, uso)
	return salidaError
}

func sesionPlataforma(ctx context.Context, out, errOut io.Writer, e entorno) (auth.Principal, bool) {
	p, err := e.autenticar(ctx, out)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "error: sesión platform-admin:", err)
		return auth.Principal{}, false
	}
	_, _ = fmt.Fprintf(out, "sesión platform-admin: %s\n", p.Sub)
	return p, true
}

func empresaCrear(ctx context.Context, args []string, out, errOut io.Writer, e entorno) int {
	var s dominio.SolicitudAlta
	var nombreComercial, telefono, email string
	fs := flag.NewFlagSet("orgctl empresa crear", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&s.RUC, "ruc", "", "RUC (11 dígitos, prefijo 10/15/17/20, dígito verificador)")
	fs.StringVar(&s.RazonSocial, "razon-social", "", "razón social")
	fs.StringVar(&s.DireccionFiscal, "direccion", "", "dirección fiscal")
	fs.StringVar(&s.Ubigeo, "ubigeo", "", "distrito INEI de 6 dígitos")
	fs.StringVar(&s.Dueno.Email, "dueno-email", "", "email del dueño (empresa-owner)")
	fs.StringVar(&s.Dueno.Nombres, "dueno-nombres", "", "nombres del dueño")
	fs.StringVar(&s.Dueno.Apellidos, "dueno-apellidos", "", "apellidos del dueño")
	fs.StringVar(&nombreComercial, "nombre-comercial", "", "nombre comercial (opcional)")
	fs.StringVar(&telefono, "telefono", "", "teléfono de la empresa (opcional)")
	fs.StringVar(&email, "email", "", "email de la empresa (opcional)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		if err == nil {
			_, _ = fmt.Fprintf(errOut, "argumentos de más: %v\n%s\n", fs.Args(), uso)
		}
		return salidaError
	}
	s.NombreComercial, s.Telefono, s.Email = opcional(nombreComercial), opcional(telefono), opcional(email)
	// Validar antes de pedir la sesión: un error de tipeo no obliga a iniciar sesión.
	if errs := s.Normalizar().Validar(); len(errs) > 0 {
		imprimirValidacion(errOut, errs)
		return salidaInvalido
	}
	p, ok := sesionPlataforma(ctx, out, errOut, e)
	if !ok {
		return salidaError
	}
	res, err := e.alta(ctx, p.Sub, s)
	var ev *dominio.ErrValidacion
	switch {
	case errors.As(err, &ev):
		imprimirValidacion(errOut, ev.Campos)
		return salidaInvalido
	case errors.Is(err, aplicacion.ErrAltaOcupada):
		_, _ = fmt.Fprintln(errOut, "otra ejecución está dando de alta ese RUC; reintentar más tarde")
		return salidaOcupado
	case err != nil:
		_, _ = fmt.Fprintln(errOut, "error:", err)
		if !errors.Is(err, aplicacion.ErrEmpresaExistente) && !errors.Is(err, aplicacion.ErrAltaDistinta) {
			_, _ = fmt.Fprintln(errOut, "el avance quedó registrado: repetir el mismo comando reanuda el alta")
		}
		return salidaError
	}
	imprimirAlta(out, res)
	return salidaOK
}

func opcional(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// campos del dominio → flags.
var flagDeCampo = map[string]string{
	"ruc": "--ruc", "razonSocial": "--razon-social", "direccionFiscal": "--direccion", "ubigeo": "--ubigeo",
	"duenoEmail": "--dueno-email", "duenoNombres": "--dueno-nombres", "duenoApellidos": "--dueno-apellidos",
	"nombreComercial": "--nombre-comercial", "telefono": "--telefono", "email": "--email",
}

func imprimirValidacion(w io.Writer, campos map[string][]string) {
	_, _ = fmt.Fprintln(w, "datos inválidos:")
	for _, c := range slices.Sorted(maps.Keys(campos)) {
		f := flagDeCampo[c]
		if f == "" {
			f = c
		}
		_, _ = fmt.Fprintf(w, "  %s: %s\n", f, strings.Join(campos[c], " "))
	}
}

func imprimirAlta(w io.Writer, r aplicacion.ResultadoAlta) {
	var b strings.Builder
	switch {
	case r.YaCompleta:
		b.WriteString("la empresa ya estaba dada de alta (sin cambios)\n")
	case r.Reanudada:
		fmt.Fprintf(&b, "alta reanudada desde el paso %s y completada\n", r.PasoInicio)
	default:
		b.WriteString("alta completada\n")
	}
	fmt.Fprintf(&b, "tenant_id: %s\norganización IdP: %s\ndueño: %s\n", r.TenantID, r.KcOrgID, r.DuenoID)
	switch {
	case r.YaCompleta:
	case r.DuenoYaRegistrado:
		b.WriteString("el dueño ya tenía cuenta: se agregó a la empresa y se le avisó por correo\n")
	default:
		b.WriteString("invitación enviada al dueño (verificar email, contraseña y TOTP)\n")
	}
	if r.OrganizacionPrevia {
		b.WriteString("se reutilizó la organización existente con ese RUC (task empresa:agregar)\n")
	}
	_, _ = io.WriteString(w, b.String())
}

func usuariosReconciliar(ctx context.Context, args []string, out, errOut io.Writer, e entorno) int {
	var tenants tenantsFlag
	fs := flag.NewFlagSet("orgctl usuarios reconciliar", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Var(&tenants, "tenant", "tenant a reconciliar (repetible; sin él, todos)")
	if err := fs.Parse(args); err != nil {
		return salidaError
	}
	if _, ok := sesionPlataforma(ctx, out, errOut, e); !ok {
		return salidaError
	}
	rep, ok, err := e.reconciliar(ctx, tenants)
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(errOut, "error:", err)
		return salidaError
	case !ok:
		_, _ = fmt.Fprintln(errOut, "otra réplica está reconciliando; reintentar más tarde")
		return salidaOcupado
	}
	if err := imprimir(out, rep); err != nil {
		return salidaError
	}
	return salidaOK
}

func snapshotsSolicitar(ctx context.Context, args []string, out, errOut io.Writer, e entorno) int {
	var tenants tenantsFlag
	fs := flag.NewFlagSet("orgctl snapshots solicitar", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Var(&tenants, "tenant", "tenant del snapshot (repetible; sin él, todos)")
	if err := fs.Parse(args); err != nil {
		return salidaError
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(errOut, "argumentos de más: %v\n%s\n", fs.Args(), uso)
		return salidaError
	}
	if _, ok := sesionPlataforma(ctx, out, errOut, e); !ok {
		return salidaError
	}
	n, err := e.snapshots(ctx, tenants)
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
		_, _ = fmt.Fprintln(errOut, "error:", err, "(no se encoló ninguno)")
		return salidaInvalido
	case err != nil:
		_, _ = fmt.Fprintf(errOut, "error: %v (encolados antes del error: %d; repetir es seguro)\n", err, n)
		return salidaError
	}
	_, _ = fmt.Fprintf(out, "snapshots encolados: %d\n", n)
	return salidaOK
}

// entornoReal: configuración del entorno (SV_*), adaptadores reales.
func entornoReal() entorno {
	return entorno{autenticar: autenticarReal, alta: altaReal, reconciliar: reconciliarReal, snapshots: snapshotsReal}
}

func autenticarReal(ctx context.Context, out io.Writer) (auth.Principal, error) {
	cfgIdP, err := config.Load[auth.Config]("SV_IDP")
	if err != nil {
		return auth.Principal{}, err
	}
	cfgKC, err := config.Load[keycloak.Config]("SV_KC")
	if err != nil {
		return auth.Principal{}, err
	}
	cfgSesion, err := config.Load[sesion.Config]("SV_ORGCTL")
	if err != nil {
		return auth.Principal{}, err
	}
	v, err := auth.NewVerifier(ctx, cfgIdP)
	if err != nil {
		return auth.Principal{}, err
	}
	return sesion.NuevoDispositivo(cfgSesion, cfgKC.URL, cfgKC.Realm, v).Autenticar(ctx, out)
}

func altaReal(ctx context.Context, actor string, s dominio.SolicitudAlta) (aplicacion.ResultadoAlta, error) {
	cfg, err := config.Load[ConfigAlta]("SV")
	if err != nil {
		return aplicacion.ResultadoAlta{}, err
	}
	cfgKC, err := config.Load[keycloak.Config]("SV_KC")
	if err != nil {
		return aplicacion.ResultadoAlta{}, err
	}
	idp, err := keycloak.Nuevo(cfgKC) //nolint:contextcheck // solo arma el cliente: sin E/S
	if err != nil {
		return aplicacion.ResultadoAlta{}, err
	}
	opts := []aplicacion.Opcion{}
	// Aviso al dueño que ya tenía cuenta (R58): opcional, como en el servicio.
	if cfgSMTP, err := config.Load[correo.Config]("SV_SMTP"); err == nil {
		avisos, err := correo.Nuevo(cfgSMTP, cfgKC.RedirectURI)
		if err != nil {
			return aplicacion.ResultadoAlta{}, err
		}
		opts = append(opts, aplicacion.ConNotificador(avisos))
	} else {
		slog.WarnContext(ctx, "sin SV_SMTP_*: no se avisará al dueño que ya tenía cuenta", slog.Any("error", err))
	}
	pool, err := datos.Open(ctx, cfg.DSNPlataforma)
	if err != nil {
		return aplicacion.ResultadoAlta{}, err
	}
	defer pool.Close()
	return aplicacion.NuevaAlta(pg.NuevaAlta(pool), idp, opts...).Crear(ctx, actor, s)
}

func reconciliarReal(ctx context.Context, tenants []uuid.UUID) (aplicacion.Reporte, bool, error) {
	cfg, err := config.Load[Config]("SV")
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	cfgKC, err := config.Load[keycloak.Config]("SV_KC")
	if err != nil {
		return aplicacion.Reporte{}, false, err
	}
	idp, err := keycloak.Nuevo(cfgKC) //nolint:contextcheck // solo arma el cliente: sin E/S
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

// snapshotsReal: pool _app (RLS; empresas_ids para "todos") y el outbox del
// servicio. Sin IdP: el caso de uso no lo usa.
func snapshotsReal(ctx context.Context, tenants []uuid.UUID) (int, error) {
	cfg, err := config.Load[Config]("SV")
	if err != nil {
		return 0, err
	}
	pool, err := datos.Open(ctx, cfg.DSNApp)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	return aplicacion.NuevoServicio(pg.NuevoRepositorio(pool), nil).SolicitarSnapshots(ctx, tenants)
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
