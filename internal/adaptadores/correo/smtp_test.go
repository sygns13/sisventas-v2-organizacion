package correo

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// servidorSMTP mínimo: acepta un mensaje y lo devuelve por el canal.
func servidorSMTP(t *testing.T) (string, int, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	msgs := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		r, w := bufio.NewReader(conn), conn
		escribir := func(s string) { _, _ = w.Write([]byte(s + "\r\n")) }
		escribir("220 prueba ESMTP")
		var data strings.Builder
		enData := false
		for {
			linea, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if enData {
				if linea == ".\r\n" {
					enData = false
					msgs <- data.String()
					escribir("250 OK")
					continue
				}
				data.WriteString(linea)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(linea)); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				escribir("250 prueba")
			case cmd == "DATA":
				enData = true
				escribir("354 fin con .")
			case cmd == "QUIT":
				escribir("221 adiós")
				return
			default:
				escribir("250 OK")
			}
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port, msgs
}

func TestAvisarAltaEmpresa(t *testing.T) {
	host, port, msgs := servidorSMTP(t)
	s, err := Nuevo(Config{Host: host, Port: port, From: "no-responder@sisventas.test"}, "https://app.sisventas.localhost/")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Un salto de línea en el nombre no inyecta cabeceras.
	if err := s.AvisarAltaEmpresa(ctx, "ana@empresa.pe", "Ñandú S.A.C.\r\nBcc: x@y.pe"); err != nil {
		t.Fatal(err)
	}
	m := <-msgs
	if !strings.Contains(m, "To: <ana@empresa.pe>") || !strings.Contains(m, "Subject: =?utf-8?q?") ||
		strings.Contains(m, "\r\nBcc:") || !strings.Contains(m, "https://app.sisventas.localhost/") {
		t.Fatalf("mensaje:\n%s", m)
	}
}

func TestAvisar_Errores(t *testing.T) {
	if _, err := Nuevo(Config{Host: "smtp"}, ""); err == nil {
		t.Fatal("sin remitente")
	}
	s, _ := Nuevo(Config{Host: "127.0.0.1", Port: 1, From: "a@b.pe"}, "")
	if err := s.AvisarAltaEmpresa(t.Context(), "x@y.pe\r\nRCPT TO:<z@w.pe>", "E"); err == nil {
		t.Fatal("destinatario con saltos")
	}
	if err := s.AvisarAltaEmpresa(t.Context(), "x@y.pe", "E"); err == nil {
		t.Fatal("servidor caído")
	}
}
