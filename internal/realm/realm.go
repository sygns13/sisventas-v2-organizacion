// Package realm mantiene la copia versionada del realm de Keycloak del repo
// identidad (realm/sisventas.yaml y el paso FGAP v2 realm-fgap/aplicar.js)
// en test/integracion/testdata/identidad, con manifiesto SHA-256, como las
// copias de contratos y catálogos (R196). La integración con Keycloak en
// Testcontainers la usa, así que corre también en la CI del servicio, donde
// no está el repo identidad (R215).
package realm

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

// Manifiesto: "<sha256>  <ruta relativa>" por línea, en el orden de Archivos.
const Manifiesto = "MANIFIESTO.sha256"

// Archivos que se copian del repo identidad (rutas relativas, con "/").
var Archivos = []string{"realm/sisventas.yaml", "realm-fgap/aplicar.js"}

// Copiar reemplaza destino con los archivos de origen (raíz del repo
// identidad) y escribe el manifiesto.
func Copiar(origen, destino string) error {
	src, err := os.OpenRoot(origen)
	if err != nil {
		return fmt.Errorf("realm: %w", err)
	}
	defer func() { _ = src.Close() }()
	if err := os.RemoveAll(destino); err != nil {
		return err
	}
	if err := os.MkdirAll(destino, 0o750); err != nil {
		return err
	}
	dst, err := os.OpenRoot(destino)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	var man bytes.Buffer
	for _, rel := range Archivos {
		b, err := src.ReadFile(rel)
		if err != nil {
			return fmt.Errorf("realm: %w", err)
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

// Verificar comprueba que la copia de dir cumple su manifiesto.
func Verificar(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("realm: %w (ejecutar `task realm:sync`)", err)
	}
	defer func() { _ = root.Close() }()
	man, err := root.ReadFile(Manifiesto)
	if err != nil {
		return fmt.Errorf("realm: %w (ejecutar `task realm:sync`)", err)
	}
	esperados := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(man))
	for sc.Scan() {
		suma, rel, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			return fmt.Errorf("realm: línea de manifiesto inválida %q", sc.Text())
		}
		esperados[rel] = suma
	}
	if err := sc.Err(); err != nil {
		return err
	}
	var errs []error
	for _, rel := range Archivos {
		esperada, ok := esperados[rel]
		if !ok {
			errs = append(errs, fmt.Errorf("%s no está en el manifiesto", rel))
			continue
		}
		b, err := root.ReadFile(rel)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s falta en la copia", rel))
			continue
		}
		if suma := sha256.Sum256(b); hex.EncodeToString(suma[:]) != esperada {
			errs = append(errs, fmt.Errorf("%s: SHA-256 distinto del manifiesto", rel))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("realm: copia alterada (ejecutar `task realm:sync`): %w", errors.Join(errs...))
	}
	return nil
}
