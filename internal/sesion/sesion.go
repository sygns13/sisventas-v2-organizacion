// Package sesion: sesión platform-admin de orgctl (R153) por OAuth 2.0
// Device Authorization Grant (RFC 8628) con el cliente público sv-orgctl del
// realm (03 T9, R235). orgctl muestra la URL y el código; el operador inicia
// sesión en su navegador (flujo browser-sv: TOTP siempre para
// platform-admin) y orgctl canjea el device_code. El token se verifica como
// en los servicios (libs-go/auth: firma, iss, aud, exp) y debe ser de un
// platform-admin sin empresa. Solo autoriza al operador: las llamadas a la
// Admin API las hace svc-organizacion y la BD, el rol de plataforma.
package sesion

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
)

// ClienteOrgctl: cliente público del realm (identidad/realm, 03 T9).
const ClienteOrgctl = "sv-orgctl"

// ErrNoPlataforma: el token no es de un platform-admin (o es de una cuenta de
// servicio, de un usuario con empresa o de otro cliente).
var ErrNoPlataforma = errors.New("sesion: se requiere un usuario platform-admin")

// Config de la sesión (prefijo SV_ORGCTL). Las URL del IdP salen de SV_KC_URL
// y SV_KC_REALM (red interna); la de verificación que ve el operador la
// devuelve Keycloak con su hostname público.
type Config struct {
	Cliente string `env:"CLIENTE" default:"sv-orgctl"`
	// Espera: cuánto se espera a que el operador autorice (además del
	// expires_in del código).
	Espera time.Duration `env:"ESPERA" default:"10m"`
}

// Autenticador obtiene el principal del operador.
type Autenticador interface {
	Autenticar(ctx context.Context, out io.Writer) (auth.Principal, error)
}

// Dispositivo implementa Autenticador con el device grant.
type Dispositivo struct {
	oauth    oauth2.Config
	verifier auth.Verifier
	espera   time.Duration
	http     *http.Client
}

// NuevoDispositivo arma el flujo contra {urlKC}/realms/{realm}.
func NuevoDispositivo(cfg Config, urlKC, realm string, v auth.Verifier) *Dispositivo {
	base := strings.TrimRight(urlKC, "/") + "/realms/" + realm + "/protocol/openid-connect"
	if cfg.Cliente == "" {
		cfg.Cliente = ClienteOrgctl
	}
	if cfg.Espera <= 0 {
		cfg.Espera = 10 * time.Minute
	}
	return &Dispositivo{
		oauth: oauth2.Config{ClientID: cfg.Cliente, Scopes: []string{"openid"}, Endpoint: oauth2.Endpoint{
			DeviceAuthURL: base + "/auth/device", TokenURL: base + "/token", AuthStyle: oauth2.AuthStyleInParams,
		}},
		verifier: v, espera: cfg.Espera, http: &http.Client{Timeout: 15 * time.Second},
	}
}

// Autenticar pide el código, lo muestra en out, espera la autorización y
// verifica el token.
func (d *Dispositivo) Autenticar(ctx context.Context, out io.Writer) (auth.Principal, error) {
	ctx, cancel := context.WithTimeout(ctx, d.espera)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, d.http)
	da, err := d.oauth.DeviceAuth(ctx)
	if err != nil {
		return auth.Principal{}, fmt.Errorf("sesion: pedir código: %w", err)
	}
	completa := da.VerificationURIComplete
	if completa == "" {
		completa = da.VerificationURI
	}
	_, _ = fmt.Fprintf(out, "Inicie sesión como platform-admin (con TOTP):\n  %s\n  (o abra %s e ingrese el código %s)\nEsperando autorización…\n",
		completa, da.VerificationURI, da.UserCode)
	tok, err := d.oauth.DeviceAccessToken(ctx, da)
	if err != nil {
		return auth.Principal{}, fmt.Errorf("sesion: autorización: %w", err)
	}
	return Verificar(ctx, d.verifier, d.oauth.ClientID, tok.AccessToken)
}

// Verificar valida el token (libs-go/auth) y exige platform-admin sin empresa
// del cliente esperado.
func Verificar(ctx context.Context, v auth.Verifier, cliente, token string) (auth.Principal, error) {
	p, err := v.Verify(ctx, token)
	if err != nil {
		return auth.Principal{}, fmt.Errorf("sesion: token: %w", err)
	}
	if p.Servicio || p.Cliente != cliente || !p.Tiene(auth.RolPlataforma) || p.TenantID != uuid.Nil {
		return auth.Principal{}, ErrNoPlataforma
	}
	return p, nil
}
