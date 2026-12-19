package graphqlapi

import "time"

// ConEsperaLote cambia la espera de los DataLoader durante una prueba.
func ConEsperaLote(d time.Duration) func() {
	antes := esperaLote
	esperaLote = d
	return func() { esperaLote = antes }
}
