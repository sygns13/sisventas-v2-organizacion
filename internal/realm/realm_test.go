package realm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dirCopia     = "../../test/integracion/testdata/identidad"
	dirIdentidad = "../../../identidad"
)

// La copia versionada cumple su manifiesto.
func TestCopiaVerificada(t *testing.T) {
	if err := Verificar(dirCopia); err != nil {
		t.Fatal(err)
	}
}

// La copia es byte a byte la del repo identidad (si el repo hermano está; en
// la CI del servicio solo están libs-go y plataforma).
func TestCopiaIgualAIdentidad(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dirIdentidad, "realm")); err != nil {
		t.Skip("sin ../identidad: se omite la comparación con la fuente")
	}
	for _, rel := range Archivos {
		a, err := os.ReadFile(filepath.Join(dirCopia, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dirIdentidad, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s difiere de ../identidad: ejecutar `task realm:sync`", rel)
		}
	}
}

func TestVerificarDetectaAlteracion(t *testing.T) {
	tmp := t.TempDir()
	if err := Copiar(dirCopia, tmp); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(tmp, "realm", "sisventas.yaml")
	b, _ := os.ReadFile(ruta)
	if err := os.WriteFile(ruta, append(b, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("se esperaba error de SHA-256, fue %v", err)
	}
	if err := os.Remove(ruta); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err == nil || !strings.Contains(err.Error(), "falta") {
		t.Fatalf("se esperaba archivo faltante, fue %v", err)
	}
	if err := Copiar(filepath.Join(tmp, "no-existe"), filepath.Join(tmp, "x")); err == nil {
		t.Fatal("origen inexistente")
	}
}
