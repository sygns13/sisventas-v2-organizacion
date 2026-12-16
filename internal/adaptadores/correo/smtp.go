// Package correo implementa aplicacion.Notificador por SMTP: el correo de
// aviso al usuario existente del realm que se agrega a otra empresa (R58;
// decisión de T6: el servicio lo envía con el mismo SMTP que Keycloak,
// variables SV_SMTP_*). Local: Mailpit, sin TLS ni autenticación.
package correo

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

// Config SMTP (prefijo SV_SMTP; las mismas variables que el realm). USER y
// PASSWORD solo en producción (P-IDN-01, RUNBOOK de identidad §6).
type Config struct {
	Host     string `env:"HOST" required:"true"`
	Port     int    `env:"PORT" default:"25"`
	From     string `env:"FROM" required:"true"`
	User     string `env:"USER"`
	Password string `env:"PASSWORD"`
	StartTLS bool   `env:"STARTTLS" default:"false"`
}

// SMTP envía los avisos. AppURL: enlace al SPA en el cuerpo.
type SMTP struct {
	cfg    Config
	appURL string
}

var _ aplicacion.Notificador = (*SMTP)(nil)

// Nuevo crea el notificador.
func Nuevo(cfg Config, appURL string) (*SMTP, error) {
	if cfg.Host == "" || cfg.From == "" {
		return nil, errors.New("correo: faltan SV_SMTP_HOST o SV_SMTP_FROM")
	}
	return &SMTP{cfg: cfg, appURL: appURL}, nil
}

// AvisarAltaEmpresa envía el aviso: ya puede elegir la empresa al entrar
// (R53). No revela otras empresas del usuario.
func (s *SMTP) AvisarAltaEmpresa(ctx context.Context, email, empresa string) error {
	empresa = sinSaltos(empresa)
	asunto := "Se le agregó a " + empresa + " en SisVentas"
	cuerpo := "Hola:\r\n\r\n" +
		"Un administrador le agregó como usuario de la empresa " + empresa + " en SisVentas.\r\n" +
		"Entre con su cuenta de siempre y elija la empresa en el selector: " + s.appURL + "\r\n\r\n" +
		"Si no esperaba este correo, comuníquese con el administrador de la empresa.\r\n"
	return s.enviar(ctx, email, asunto, cuerpo)
}

func sinSaltos(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func (s *SMTP) mensaje(para, asunto, cuerpo string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: SisVentas <%s>\r\n", s.cfg.From)
	fmt.Fprintf(&b, "To: <%s>\r\n", para)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", asunto))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(cuerpo)
	return b.Bytes()
}

// enviar: SMTP con el deadline del ctx sobre la conexión (net/smtp no
// recibe ctx).
func (s *SMTP) enviar(ctx context.Context, para, asunto, cuerpo string) error {
	if strings.ContainsAny(para, "\r\n<>") {
		return errors.New("correo: destinatario inválido")
	}
	dir := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", dir)
	if err != nil {
		return fmt.Errorf("correo: conectar: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("correo: saludo: %w", err)
	}
	defer func() { _ = c.Close() }()
	if s.cfg.StartTLS {
		if err := c.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("correo: STARTTLS: %w", err)
		}
	}
	if s.cfg.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.cfg.User, s.cfg.Password, s.cfg.Host)); err != nil {
			return fmt.Errorf("correo: autenticación: %w", err)
		}
	}
	if err := c.Mail(s.cfg.From); err != nil {
		return fmt.Errorf("correo: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(para); err != nil {
		return fmt.Errorf("correo: RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("correo: DATA: %w", err)
	}
	if _, err := w.Write(s.mensaje(para, asunto, cuerpo)); err != nil {
		return fmt.Errorf("correo: escribir: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("correo: cerrar DATA: %w", err)
	}
	return c.Quit()
}
