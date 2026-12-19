package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

func TestUso(t *testing.T) {
	for _, args := range [][]string{nil, {"usuarios"}, {"empresa", "crear"}, {"usuarios", "reconciliar", "-tenant", "x"}} {
		var out, errOut bytes.Buffer
		if c := ejecutar(args, &out, &errOut); c != 1 || errOut.Len() == 0 {
			t.Errorf("%v: código %d, stderr %q", args, c, errOut.String())
		}
	}
}

func TestImprimir(t *testing.T) {
	var b bytes.Buffer
	tid := uuid.New()
	_ = imprimir(&b, aplicacion.Reporte{Tenants: 2, Usuarios: 1, Corregidos: map[string]int{"roles": 1},
		SinResolver: []aplicacion.Diferencia{{Tenant: tid, Usuario: "u1", Tipo: aplicacion.MiembroSinPerfil}}})
	s := b.String()
	for _, want := range []string{"tenants: 2", "usuarios corregidos: 1", "  roles: 1", "sin resolver: 1", "tenant=" + tid.String(), "tipo=miembro_sin_perfil"} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %q en\n%s", want, s)
		}
	}
}
