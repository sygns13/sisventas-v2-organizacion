package contratos

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dirCopia     = "../../contratos/eventos"
	dirContratos = "../../../contratos/eventos"
)

// La copia versionada cumple su manifiesto.
func TestCopiaVerificada(t *testing.T) {
	if err := Verificar(dirCopia); err != nil {
		t.Fatal(err)
	}
}

// La copia es byte a byte la de contratos (si el repo hermano está; en la
// CI del servicio solo están libs-go y plataforma).
func TestCopiaIgualAContratos(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dirContratos, "_comun")); err != nil {
		t.Skip("sin ../contratos: se omite la comparación con la fuente")
	}
	fuente, err := Archivos(dirContratos)
	if err != nil {
		t.Fatal(err)
	}
	copia, err := Archivos(dirCopia)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(fuente, ",") != strings.Join(copia, ",") {
		t.Fatalf("archivos distintos de contratos/eventos: ejecutar `task contratos:sync`\nfuente %v\ncopia  %v", fuente, copia)
	}
	for _, rel := range fuente {
		a, _ := os.ReadFile(filepath.Join(dirCopia, filepath.FromSlash(rel)))
		b, _ := os.ReadFile(filepath.Join(dirContratos, filepath.FromSlash(rel)))
		if !bytes.Equal(a, b) {
			t.Errorf("%s difiere de contratos/eventos: ejecutar `task contratos:sync`", rel)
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
	ruta := filepath.Join(tmp, "organizacion", "EmpresaActualizada.v1.schema.json")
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
}

func TestIncluido(t *testing.T) {
	for rel, want := range map[string]bool{
		"_comun/sobre.v1.schema.json":                      true,
		"_tipos/organizacion.v1.schema.json":               true,
		"_tipos/catalogo.v1.schema.json":                   false,
		"organizacion/EmpresaActualizada.v1.schema.json":   true,
		"organizacion/ejemplos/EmpresaActualizada.v1.json": false,
		"ventas/VentaConfirmada.v1.schema.json":            false,
	} {
		if got := incluido(rel); got != want {
			t.Errorf("%s: %v, se esperaba %v", rel, got, want)
		}
	}
}

// El validador acepta el ejemplo del contrato y rechaza un payload incompleto.
func TestValidador(t *testing.T) {
	v, err := NuevoValidador(dirCopia)
	if err != nil {
		t.Fatal(err)
	}
	ejemplo := filepath.Join(dirContratos, "organizacion", "ejemplos", "EstablecimientoActualizado.v1.json")
	if b, err := os.ReadFile(ejemplo); err == nil {
		if err := v.Validar("pe.sisventas.organizacion.EstablecimientoActualizado.v1", b); err != nil {
			t.Fatalf("el ejemplo del contrato no valida: %v", err)
		}
	}
	if err := v.Validar("pe.sisventas.organizacion.EmpresaActualizada.v1", []byte(`{"specversion":"1.0"}`)); err == nil {
		t.Fatal("un sobre incompleto debe fallar")
	}
	if err := v.Validar("pe.sisventas.ventas.VentaConfirmada.v1", []byte(`{}`)); err == nil {
		t.Fatal("un type ajeno debe fallar")
	}
}

// La copia del proto cumple su manifiesto y es la de contratos (si está).
func TestCopiaProto(t *testing.T) {
	const copia, fuente = "../../contratos/proto", "../../../contratos/proto"
	if err := Proto.Verificar(copia); err != nil {
		t.Fatal(err)
	}
	archivos, err := Proto.Archivos(copia)
	if err != nil || len(archivos) != 1 || archivos[0] != "sv/organizacion/v1/organizacion.proto" {
		t.Fatalf("archivos del proto: %v, %v", archivos, err)
	}
	if _, err := os.Stat(fuente); err != nil {
		t.Skip("sin ../contratos: se omite la comparación con la fuente")
	}
	a, _ := os.ReadFile(filepath.Join(copia, filepath.FromSlash(archivos[0])))
	b, _ := os.ReadFile(filepath.Join(fuente, filepath.FromSlash(archivos[0])))
	if !bytes.Equal(a, b) {
		t.Errorf("%s difiere de contratos/proto: ejecutar `task contratos:sync`", archivos[0])
	}
}

// La copia del SDL cumple su manifiesto y es la de contratos (si está).
func TestCopiaGraphQL(t *testing.T) {
	const copia, fuente = "../../contratos/graphql", "../../../contratos/graphql"
	if err := GraphQL.Verificar(copia); err != nil {
		t.Fatal(err)
	}
	archivos, err := GraphQL.Archivos(copia)
	if err != nil || len(archivos) != 1 || archivos[0] != "organizacion.graphql" {
		t.Fatalf("archivos del SDL: %v, %v", archivos, err)
	}
	if _, err := os.Stat(fuente); err != nil {
		t.Skip("sin ../contratos: se omite la comparación con la fuente")
	}
	a, _ := os.ReadFile(filepath.Join(copia, archivos[0]))
	b, _ := os.ReadFile(filepath.Join(fuente, archivos[0]))
	if !bytes.Equal(a, b) {
		t.Errorf("%s difiere de contratos/graphql: ejecutar `task contratos:sync`", archivos[0])
	}
}
