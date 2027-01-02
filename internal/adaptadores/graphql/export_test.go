package graphqlapi

import (
	"context"
	"sync/atomic"
	"time"
)

// ConEsperaLote cambia la espera de los DataLoader durante una prueba.
func ConEsperaLote(d time.Duration) func() {
	antes := esperaLote
	esperaLote = d
	return func() { esperaLote = antes }
}

// LlamadasCargarVarios: lecturas que hace cargarVarios con n claves.
func LlamadasCargarVarios(ctx context.Context, n int) (int64, error) {
	var llamadas atomic.Int64
	l := nuevoCargador(porClave(func(_ context.Context, ks []int) ([]int, error) {
		llamadas.Add(1)
		return ks, nil
	}, func(k int) int { return k }))
	ks := make([]int, n)
	for i := range ks {
		ks[i] = i
	}
	_, err := cargarVarios(ctx, l, ks)
	return llamadas.Load(), err
}
