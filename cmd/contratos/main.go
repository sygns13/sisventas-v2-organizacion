// Comando contratos: copia los contratos de Organización del repo contratos
// a este repo, con manifiesto SHA-256 (task contratos:sync): los JSON Schema
// de eventos (contratos/eventos → contratos/eventos, R196) y el gRPC interno
// (contratos/proto/sv/organizacion → contratos/proto, T7; fuente de los
// stubs de task proto:gen).
//
//	go run ./cmd/contratos [-origen ../contratos/eventos] [-destino contratos/eventos] \
//	    [-proto-origen ../contratos/proto] [-proto-destino contratos/proto]
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sygns13/sisventas-v2-organizacion/internal/contratos"
)

func main() {
	origen := flag.String("origen", "../contratos/eventos", "esquemas de eventos del repo contratos")
	destino := flag.String("destino", "contratos/eventos", "copia versionada en este repo")
	protoOrigen := flag.String("proto-origen", "../contratos/proto", "proto del repo contratos")
	protoDestino := flag.String("proto-destino", "contratos/proto", "copia versionada del proto en este repo")
	flag.Parse()

	for _, c := range []struct {
		copia           contratos.Copia
		origen, destino string
	}{
		{contratos.Eventos, *origen, *destino},
		{contratos.Proto, *protoOrigen, *protoDestino},
	} {
		if err := c.copia.Copiar(c.origen, c.destino); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		archivos, _ := c.copia.Archivos(c.destino)
		fmt.Printf("✔ copiados %d archivos (%s) de %s a %s\n", len(archivos), c.copia.Nombre, c.origen, c.destino)
	}
}
