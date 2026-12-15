// Package contratos mantiene la copia versionada de los JSON Schema de los
// eventos de Organización (contratos/eventos: _comun, _tipos/organizacion y
// organizacion/) en contratos/eventos/ de este repo, con un manifiesto
// SHA-256, como la copia de catálogos (R180). Las pruebas de contrato de
// eventos validan contra esta copia, así que corren también en la CI del
// servicio (donde no está el repo contratos).
package contratos

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Manifiesto: "<sha256>  <ruta relativa>" por línea, ordenado.
const Manifiesto = "MANIFIESTO.sha256"

// Qué se copia de contratos/eventos (rutas relativas, con "/").
var incluir = []string{"_comun/", "_tipos/organizacion.v1.schema.json", "organizacion/"}

func incluido(rel string) bool {
	if !strings.HasSuffix(rel, ".schema.json") {
		return false
	}
	for _, p := range incluir {
		if rel == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p) && !strings.Contains(rel[len(p):], "/")) {
			return true
		}
	}
	return false
}

// Archivos lista los esquemas incluidos bajo dir (rutas relativas, ordenadas).
func Archivos(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(ruta string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, ruta)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); incluido(rel) {
			out = append(out, rel)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

// Copiar reemplaza destino con los esquemas de origen (contratos/eventos)
// y escribe el manifiesto.
func Copiar(origen, destino string) error {
	archivos, err := Archivos(origen)
	if err != nil {
		return fmt.Errorf("contratos: listar %s: %w", origen, err)
	}
	if len(archivos) == 0 {
		return fmt.Errorf("contratos: %s no tiene esquemas de organizacion", origen)
	}
	if err := os.RemoveAll(destino); err != nil {
		return err
	}
	if err := os.MkdirAll(destino, 0o750); err != nil {
		return err
	}
	// os.Root: las rutas relativas no pueden salir de origen ni de destino.
	src, err := os.OpenRoot(origen)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenRoot(destino)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	var man bytes.Buffer
	for _, rel := range archivos {
		b, err := src.ReadFile(rel)
		if err != nil {
			return err
		}
		if err := dst.MkdirAll(path.Dir(rel), 0o750); err != nil {
			return err
		}
		if err := dst.WriteFile(rel, b, 0o600); err != nil {
			return err
		}
		suma := sha256.Sum256(b)
		fmt.Fprintf(&man, "%s  %s\n", hex.EncodeToString(suma[:]), rel)
	}
	return dst.WriteFile(Manifiesto, man.Bytes(), 0o600)
}

// Verificar comprueba que la copia de dir cumple su manifiesto: mismos
// archivos y mismos SHA-256.
func Verificar(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("contratos: %w (ejecutar `task contratos:sync`)", err)
	}
	defer func() { _ = root.Close() }()
	man, err := root.ReadFile(Manifiesto)
	if err != nil {
		return fmt.Errorf("contratos: %w (ejecutar `task contratos:sync`)", err)
	}
	esperados := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(man))
	for sc.Scan() {
		suma, rel, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			return fmt.Errorf("contratos: línea de manifiesto inválida %q", sc.Text())
		}
		esperados[rel] = suma
	}
	if err := sc.Err(); err != nil {
		return err
	}
	archivos, err := Archivos(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, rel := range archivos {
		b, err := root.ReadFile(rel)
		if err != nil {
			return err
		}
		suma := sha256.Sum256(b)
		switch esperada, ok := esperados[rel]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%s no está en el manifiesto", rel))
		case esperada != hex.EncodeToString(suma[:]):
			errs = append(errs, fmt.Errorf("%s: SHA-256 distinto del manifiesto", rel))
		}
		delete(esperados, rel)
	}
	for rel := range esperados {
		errs = append(errs, fmt.Errorf("%s falta en la copia", rel))
	}
	if len(errs) > 0 {
		return fmt.Errorf("contratos: copia de esquemas alterada (ejecutar `task contratos:sync`): %w", errors.Join(errs...))
	}
	return nil
}

// Validador compila los esquemas de evento de dir.
type Validador struct {
	dir string
	c   *jsonschema.Compiler
}

// NuevoValidador verifica la copia de dir y prepara el compilador (draft
// 2020-12, con format).
func NuevoValidador(dir string) (*Validador, error) {
	if err := Verificar(dir); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	return &Validador{dir: dir, c: c}, nil
}

// Validar valida el sobre JSON de un evento contra el esquema de su type
// (pe.sisventas.organizacion.<Evento>.v<N> → organizacion/<Evento>.v<N>.schema.json).
func (v *Validador) Validar(tipo string, sobre []byte) error {
	partes := strings.Split(tipo, ".")
	if len(partes) != 5 || partes[0] != "pe" || partes[1] != "sisventas" || partes[2] != "organizacion" {
		return fmt.Errorf("contratos: type %q no es de organizacion", tipo)
	}
	abs, err := filepath.Abs(filepath.Join(v.dir, "organizacion", partes[3]+"."+partes[4]+".schema.json"))
	if err != nil {
		return err
	}
	esquema, err := v.c.Compile(abs)
	if err != nil {
		return fmt.Errorf("contratos: compilar esquema de %s: %w", tipo, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(sobre))
	if err != nil {
		return err
	}
	return esquema.Validate(inst)
}
