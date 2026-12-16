// Comando realm: copia el realm de Keycloak del repo identidad
// (realm/sisventas.yaml y realm-fgap/aplicar.js) a
// test/integracion/testdata/identidad, con manifiesto SHA-256
// (task realm:sync; R215).
//
//	go run ./cmd/realm [-origen ../identidad] [-destino test/integracion/testdata/identidad]
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sygns13/sisventas-v2-organizacion/internal/realm"
)

func main() {
	origen := flag.String("origen", "../identidad", "raíz del repo identidad")
	destino := flag.String("destino", "test/integracion/testdata/identidad", "copia versionada en este repo")
	flag.Parse()

	if err := realm.Copiar(*origen, *destino); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("✔ copiados %d archivos de %s a %s\n", len(realm.Archivos), *origen, *destino)
}
