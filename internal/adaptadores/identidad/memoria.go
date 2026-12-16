// Package identidad implementa aplicacion.IdentidadPort. Hasta T6 (adaptador
// de la Admin API de Keycloak) solo hay un doble en memoria: lo usan las
// pruebas y el servicio. Mientras usuarios_empresa esté vacía (los usuarios
// llegan con T6), el servicio no tiene a quién recalcular mfa_requerido.
package identidad

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

// Memoria guarda los atributos fijados. Fallo, si no es nil, hace fallar
// cada llamada (pruebas del 503).
type Memoria struct {
	mu             sync.Mutex
	usuarios       map[string]bool
	organizaciones map[uuid.UUID]bool
	llamadas       int
	Fallo          error
}

var _ aplicacion.IdentidadPort = (*Memoria)(nil)

// NuevaMemoria crea el doble vacío.
func NuevaMemoria() *Memoria {
	return &Memoria{usuarios: map[string]bool{}, organizaciones: map[uuid.UUID]bool{}}
}

// FijarMfaRequerido guarda el atributo del usuario.
func (m *Memoria) FijarMfaRequerido(ctx context.Context, usuario string, requerido bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas++
	if err := m.error(ctx); err != nil {
		return err
	}
	m.usuarios[usuario] = requerido
	return nil
}

// FijarMfaOrganizacion guarda el atributo de la organización.
func (m *Memoria) FijarMfaOrganizacion(ctx context.Context, tenantID uuid.UUID, obligatorio bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas++
	if err := m.error(ctx); err != nil {
		return err
	}
	m.organizaciones[tenantID] = obligatorio
	return nil
}

func (m *Memoria) error(ctx context.Context) error {
	if m.Fallo != nil {
		return m.Fallo
	}
	return ctx.Err()
}

// MfaRequerido devuelve el atributo del usuario y si se fijó.
func (m *Memoria) MfaRequerido(usuario string) (valor, fijado bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	valor, fijado = m.usuarios[usuario]
	return valor, fijado
}

// MfaOrganizacion devuelve el atributo de la organización y si se fijó.
func (m *Memoria) MfaOrganizacion(tenantID uuid.UUID) (valor, fijado bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	valor, fijado = m.organizaciones[tenantID]
	return valor, fijado
}

// Llamadas: número de llamadas recibidas (también las fallidas).
func (m *Memoria) Llamadas() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.llamadas
}
