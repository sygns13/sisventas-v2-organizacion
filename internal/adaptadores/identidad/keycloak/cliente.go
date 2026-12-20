// Package keycloak implementa aplicacion.IdentidadPort con la Admin API de
// Keycloak 26.8.2 (03-organizacion design §4), con la cuenta de servicio
// svc-organizacion (client credentials; FGAP v2 de tipo completo sin
// escalada, R47, más view-users/view-organizations, R205).
//
// ORG-NF2 (ADR-007): cada llamada tiene timeout y respeta el ctx (el caso de
// uso pone el deadline de 5 s del comando); solo se reintentan, con backoff,
// las llamadas idempotentes; un circuit breaker corta las llamadas mientras
// el IdP falla. Trazas con el atributo idp.operacion y la métrica
// organizacion_idp_errores_total. Los logs no muestran emails.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

const instrumentacion = "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/identidad/keycloak"

// Config del adaptador (prefijo SV_KC). El secreto sale del .env local o del
// secreto del despliegue (SV_IDP_CLIENT_ORGANIZACION_SECRET), nunca de git.
type Config struct {
	// URL base de Keycloak por la red interna (http://keycloak:8080).
	URL          string `env:"URL" required:"true"`
	Realm        string `env:"REALM" default:"sisventas"`
	ClientID     string `env:"CLIENT_ID" default:"svc-organizacion"`
	ClientSecret string `env:"CLIENT_SECRET" required:"true"`
	// ClienteSPA y RedirectURI: a dónde vuelve el usuario después de la
	// invitación (execute-actions-email).
	ClienteSPA  string `env:"CLIENTE_SPA" default:"sisventas-spa"`
	RedirectURI string `env:"REDIRECT_URI" required:"true"`
	// VigenciaInvitacion: validez del enlace de la invitación (lifespan de
	// execute-actions-email), entre 1 h y 30 días (R212).
	VigenciaInvitacion time.Duration `env:"INVITACION_VIGENCIA" default:"72h"`
	// Timeout de cada llamada (el deadline del comando lo pone el caso de uso).
	Timeout time.Duration `env:"TIMEOUT" default:"5s"`
	// Intentos de una llamada idempotente (1 = sin reintentos).
	Intentos int `env:"INTENTOS" default:"3"`
	// Circuit breaker: fallos seguidos que lo abren y pausa antes de probar.
	BreakerFallos int           `env:"BREAKER_FALLOS" default:"5"`
	BreakerPausa  time.Duration `env:"BREAKER_PAUSA" default:"30s"`
}

// ErrorHTTP: respuesta no esperada de la Admin API.
type ErrorHTTP struct {
	Operacion string
	Estado    int
	Mensaje   string
}

func (e *ErrorHTTP) Error() string {
	return fmt.Sprintf("keycloak %s: HTTP %d %s", e.Operacion, e.Estado, e.Mensaje)
}

// Unwrap: 404 → dominio.ErrNoEncontrado.
func (e *ErrorHTTP) Unwrap() error {
	if e.Estado == http.StatusNotFound {
		return dominio.ErrNoEncontrado
	}
	return nil
}

func estadoHTTP(err error) int {
	var e *ErrorHTTP
	if errors.As(err, &e) {
		return e.Estado
	}
	return 0
}

// Cliente de la Admin API.
type Cliente struct {
	cfg     Config
	admin   string // {URL}/admin/realms/{realm}
	http    *http.Client
	token   oauth2.TokenSource
	breaker *breaker
	tracer  trace.Tracer
	errores metric.Int64Counter
	orgs    *cacheOrgs
	esperar func(ctx context.Context, d time.Duration) error // backoff (pruebas)
	apiMu   sync.Mutex
	apiID   string // UUID de sisventas-api (alta, T9)
}

// Nuevo crea el cliente; no llama al IdP (el token se pide en la primera
// llamada).
// VigenciaInvitacionPredeterminada: 3 días (R212).
const VigenciaInvitacionPredeterminada = 72 * time.Hour

func Nuevo(cfg Config) (*Cliente, error) {
	if cfg.URL == "" || cfg.ClientSecret == "" || cfg.RedirectURI == "" {
		return nil, errors.New("keycloak: faltan URL, CLIENT_SECRET o REDIRECT_URI")
	}
	if cfg.Intentos < 1 {
		cfg.Intentos = 1
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.VigenciaInvitacion == 0 {
		cfg.VigenciaInvitacion = VigenciaInvitacionPredeterminada
	}
	if cfg.VigenciaInvitacion < time.Hour || cfg.VigenciaInvitacion > 30*24*time.Hour {
		return nil, fmt.Errorf("keycloak: INVITACION_VIGENCIA %s fuera de rango (1h a 720h)", cfg.VigenciaInvitacion)
	}
	base := strings.TrimRight(cfg.URL, "/")
	hc := &http.Client{Timeout: cfg.Timeout, Transport: otelhttp.NewTransport(http.DefaultTransport)}
	cc := clientcredentials.Config{
		ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret,
		TokenURL: base + "/realms/" + cfg.Realm + "/protocol/openid-connect/token",
	}
	// El token se pide con un contexto propio (la caché lo comparte entre
	// peticiones) y el timeout del cliente HTTP.
	ts := cc.TokenSource(context.WithValue(context.Background(), oauth2.HTTPClient, hc))
	errores, err := otel.Meter(instrumentacion).Int64Counter("organizacion_idp_errores_total",
		metric.WithDescription("Llamadas a la Admin API del IdP que fallaron, por operación"))
	if err != nil {
		return nil, fmt.Errorf("keycloak: métrica: %w", err)
	}
	return &Cliente{
		cfg: cfg, admin: base + "/admin/realms/" + cfg.Realm, http: hc, token: oauth2.ReuseTokenSource(nil, ts),
		breaker: nuevoBreaker(cfg.BreakerFallos, cfg.BreakerPausa, time.Now), tracer: otel.Tracer(instrumentacion),
		errores: errores, orgs: &cacheOrgs{ids: map[string]string{}}, esperar: dormir,
	}, nil
}

func dormir(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// peticion: una llamada a la Admin API.
type peticion struct {
	op          string // idp.operacion
	metodo      string
	ruta        string // relativa a /admin/realms/{realm}, ya escapada
	cuerpo      any
	idempotente bool
	ok          []int // estados aceptados además de 2xx (p. ej. 404 al quitar)
	salida      any   // JSON de respuesta
}

// hacer ejecuta la petición con breaker, reintentos (solo idempotentes),
// traza y métrica. Devuelve las cabeceras de la respuesta (el cuerpo ya se
// leyó en p.salida) o el error.
func (c *Cliente) hacer(ctx context.Context, p peticion) (http.Header, error) {
	ctx, span := c.tracer.Start(ctx, "idp."+p.op, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("idp.operacion", p.op)))
	defer span.End()
	res, err := c.conReintentos(ctx, p)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "idp")
		c.errores.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("operacion", p.op)))
	}
	return res, err
}

func (c *Cliente) conReintentos(ctx context.Context, p peticion) (http.Header, error) {
	intentos := 1
	if p.idempotente {
		intentos = c.cfg.Intentos
	}
	var err error
	for i := range intentos {
		if i > 0 {
			// Backoff exponencial con jitter: 100 ms, 200 ms, 400 ms…
			d := time.Duration(100<<(i-1))*time.Millisecond + time.Duration(rand.Int64N(int64(50*time.Millisecond))) //nolint:gosec // G404: jitter, no criptografía
			if e := c.esperar(ctx, d); e != nil {
				return nil, errors.Join(err, e)
			}
		}
		var res http.Header
		res, err = c.unaVez(ctx, p)
		if err == nil || !reintentable(err) {
			return res, err
		}
	}
	return nil, err
}

// reintentable: fallo de red o del IdP (5xx, 429); no los 4xx ni el
// breaker abierto ni el ctx vencido.
func reintentable(err error) bool {
	if errors.Is(err, ErrCircuitoAbierto) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	s := estadoHTTP(err)
	return s == 0 || s >= 500 || s == http.StatusTooManyRequests
}

func (c *Cliente) unaVez(ctx context.Context, p peticion) (http.Header, error) {
	if err := c.breaker.permitir(); err != nil {
		return nil, err
	}
	res, err := c.enviar(ctx, p)
	// Cuentan como fallo del IdP la red y los 5xx; un 4xx es una respuesta.
	c.breaker.resultado(err == nil || (estadoHTTP(err) != 0 && estadoHTTP(err) < 500))
	return res, err
}

func (c *Cliente) enviar(ctx context.Context, p peticion) (http.Header, error) {
	var cuerpo io.Reader
	if p.cuerpo != nil {
		b, err := json.Marshal(p.cuerpo)
		if err != nil {
			return nil, fmt.Errorf("keycloak %s: %w", p.op, err)
		}
		cuerpo = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, p.metodo, c.admin+p.ruta, cuerpo)
	if err != nil {
		return nil, fmt.Errorf("keycloak %s: %w", p.op, err)
	}
	tok, err := c.token.Token()
	if err != nil {
		return nil, fmt.Errorf("keycloak %s: token de %s: %w", p.op, c.cfg.ClientID, err)
	}
	tok.SetAuthHeader(req)
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req) //nolint:gosec // G704: URL de la configuración (red interna)
	if err != nil {
		return nil, fmt.Errorf("keycloak %s: %w", p.op, err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("keycloak %s: leer respuesta: %w", p.op, err)
	}
	if (res.StatusCode < 200 || res.StatusCode > 299) && !contiene(p.ok, res.StatusCode) {
		return res.Header, &ErrorHTTP{Operacion: p.op, Estado: res.StatusCode, Mensaje: mensaje(b)}
	}
	if p.salida != nil && res.StatusCode >= 200 && res.StatusCode <= 299 && len(b) > 0 {
		if err := json.Unmarshal(b, p.salida); err != nil {
			return res.Header, fmt.Errorf("keycloak %s: respuesta: %w", p.op, err)
		}
	}
	return res.Header, nil
}

func contiene(v []int, x int) bool {
	for _, y := range v {
		if y == x {
			return true
		}
	}
	return false
}

// mensaje: errorMessage/error del cuerpo (sin datos del usuario; KC no los
// incluye en estos mensajes), recortado.
func mensaje(b []byte) string {
	var m struct {
		ErrorMessage string `json:"errorMessage"`
		Error        string `json:"error"`
	}
	_ = json.Unmarshal(b, &m)
	s := m.ErrorMessage
	if s == "" {
		s = m.Error
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
