package identidad

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Alta de empresa (orgctl, T9): registro explícito de organizaciones. Las
// operaciones de usuarios siguen tratando como existente a cualquier tenant
// (pruebas de T6); estas solo ven lo creado o sembrado aquí.

var _ aplicacion.IdentidadAlta = (*Memoria)(nil)

// SembrarOrganizacion registra una organización previa (p. ej. de task
// empresa:agregar, R159).
func (m *Memoria) SembrarOrganizacion(o aplicacion.OrganizacionIdP) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o.ID == "" {
		o.ID = uuid.NewString()
	}
	m.orgsAlta()[o.Alias] = o
}

// Organizaciones devuelve las organizaciones registradas.
func (m *Memoria) Organizaciones() []aplicacion.OrganizacionIdP {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]aplicacion.OrganizacionIdP, 0, len(m.orgs))
	for _, o := range m.orgs {
		out = append(out, o)
	}
	return out
}

// GruposCreados: grupos rol-* creados por AsegurarGruposRol en el tenant.
func (m *Memoria) GruposCreados(tenantID uuid.UUID) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.grupos[tenantID])
}

func (m *Memoria) orgsAlta() map[string]aplicacion.OrganizacionIdP {
	if m.orgs == nil {
		m.orgs = map[string]aplicacion.OrganizacionIdP{}
		m.grupos = map[uuid.UUID][]string{}
	}
	return m.orgs
}

// OrganizacionPorRUC busca por el atributo ruc.
func (m *Memoria) OrganizacionPorRUC(ctx context.Context, ruc string) (aplicacion.OrganizacionIdP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "OrganizacionPorRUC"); err != nil {
		return aplicacion.OrganizacionIdP{}, err
	}
	var hall []aplicacion.OrganizacionIdP
	for _, o := range m.orgsAlta() {
		if o.RUC == ruc {
			hall = append(hall, o)
		}
	}
	switch len(hall) {
	case 0:
		return aplicacion.OrganizacionIdP{}, dominio.ErrNoEncontrado
	case 1:
		return hall[0], nil
	default:
		return aplicacion.OrganizacionIdP{}, fmt.Errorf("%w: %d organizaciones con ruc %s", aplicacion.ErrOrganizacionAjena, len(hall), ruc)
	}
}

// OrganizacionPorAlias busca por alias.
func (m *Memoria) OrganizacionPorAlias(ctx context.Context, alias string) (aplicacion.OrganizacionIdP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "OrganizacionPorAlias"); err != nil {
		return aplicacion.OrganizacionIdP{}, err
	}
	o, ok := m.orgsAlta()[alias]
	if !ok {
		return aplicacion.OrganizacionIdP{}, dominio.ErrNoEncontrado
	}
	return o, nil
}

// CrearOrganizacion registra la organización (alias único).
func (m *Memoria) CrearOrganizacion(ctx context.Context, o aplicacion.OrganizacionIdP, mfaAdmins bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "CrearOrganizacion"); err != nil {
		return "", err
	}
	if _, ok := m.orgsAlta()[o.Alias]; ok {
		return "", fmt.Errorf("memoria: alias %s ya existe (409)", o.Alias)
	}
	o.ID = uuid.NewString()
	m.orgs[o.Alias] = o
	if t, err := uuid.Parse(o.Alias); err == nil {
		m.organizaciones[t] = mfaAdmins
	}
	return o.ID, nil
}

// AsegurarGruposRol crea los grupos que falten (idempotente).
func (m *Memoria) AsegurarGruposRol(ctx context.Context, tenantID uuid.UUID, roles []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "AsegurarGruposRol"); err != nil {
		return err
	}
	if _, ok := m.orgsAlta()[tenantID.String()]; !ok {
		return fmt.Errorf("memoria: organización %s: %w", tenantID, dominio.ErrNoEncontrado)
	}
	for _, r := range roles {
		if !slices.Contains(m.grupos[tenantID], r) {
			m.grupos[tenantID] = append(m.grupos[tenantID], r)
		}
	}
	m.sinGrupo[tenantID] = slices.DeleteFunc(m.sinGrupo[tenantID], func(r string) bool { return slices.Contains(roles, r) })
	return nil
}

// OperacionDeUsuario devuelve creado_por_op.
func (m *Memoria) OperacionDeUsuario(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inicio(ctx, "OperacionDeUsuario"); err != nil {
		return "", err
	}
	c, err := m.cuenta(id)
	if err != nil {
		return "", err
	}
	return c.Op, nil
}
