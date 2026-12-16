package keycloak

import (
	"errors"
	"sync"
	"time"
)

// ErrCircuitoAbierto: el breaker está abierto (el IdP viene fallando); la
// llamada no se intenta.
var ErrCircuitoAbierto = errors.New("keycloak: circuit breaker abierto")

// breaker: cerrado → (fallos seguidos ≥ umbral) abierto → (pausa) medio
// abierto: deja pasar una prueba; si sale bien se cierra, si no vuelve a
// abrirse (ORG-NF2, ADR-007).
type breaker struct {
	mu           sync.Mutex
	umbral       int
	pausa        time.Duration
	ahora        func() time.Time
	fallos       int
	abiertoHasta time.Time
	probando     bool
}

func nuevoBreaker(umbral int, pausa time.Duration, ahora func() time.Time) *breaker {
	if umbral < 1 {
		umbral = 5
	}
	if pausa <= 0 {
		pausa = 30 * time.Second
	}
	return &breaker{umbral: umbral, pausa: pausa, ahora: ahora}
}

// permitir devuelve ErrCircuitoAbierto si la llamada no debe intentarse.
func (b *breaker) permitir() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fallos < b.umbral {
		return nil
	}
	if b.ahora().Before(b.abiertoHasta) || b.probando {
		return ErrCircuitoAbierto
	}
	b.probando = true // medio abierto: una sola prueba
	return nil
}

// resultado registra el desenlace de una llamada permitida.
func (b *breaker) resultado(ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.probando = false
	if ok {
		b.fallos = 0
		return
	}
	b.fallos++
	if b.fallos >= b.umbral {
		b.abiertoHasta = b.ahora().Add(b.pausa)
	}
}
