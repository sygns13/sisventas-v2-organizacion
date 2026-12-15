package permisos_test

import (
	"testing"

	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// La política embebida es válida (roles y permisos bien formados).
func TestPolitica(t *testing.T) {
	if permisos.Politica() == nil {
		t.Fatal("política nil")
	}
}
