package aplicacion

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// TipoOrganizacionSnapshot: instantánea del tenant (design §5; ADR-015 §7).
const TipoOrganizacionSnapshot = "pe.sisventas.organizacion.OrganizacionSnapshot.v1"

// EstadoTenant: estado completo de un tenant (gRPC ObtenerEstadoTenant y
// data de OrganizacionSnapshot, design §3.2).
type EstadoTenant struct {
	Empresa          dominio.Empresa
	Establecimientos []dominio.Establecimiento
	Tasas            []dominio.TasaImpuesto
	Modulos          dominio.Modulos
	Preferencias     dominio.Preferencias
	// Usuarios: los que existen en el IdP (sin PENDIENTE_IDP ni FALLIDO,
	// que nunca se publicaron: decisión de T7).
	Usuarios []dominio.UsuarioEmpresa
}

// EstadoTenantVista: EstadoTenant de contratos (_tipos/organizacion).
type EstadoTenantVista struct {
	Empresa          EmpresaVista           `json:"empresa"`
	Establecimientos []EstablecimientoVista `json:"establecimientos"`
	Tasas            []TasaImpuestoVista    `json:"tasas"`
	Modulos          ModulosVista           `json:"modulos"`
	Preferencias     PreferenciasVista      `json:"preferencias"`
	Usuarios         []UsuarioEventoVista   `json:"usuarios"`
}

// VistaEstadoTenant convierte el estado.
func VistaEstadoTenant(e EstadoTenant) EstadoTenantVista {
	v := EstadoTenantVista{
		Empresa:          VistaEmpresa(e.Empresa),
		Establecimientos: make([]EstablecimientoVista, 0, len(e.Establecimientos)),
		Tasas:            VistaTasas(e.Tasas).Tasas,
		Modulos:          VistaModulos(e.Modulos),
		Preferencias:     VistaPreferencias(e.Preferencias),
		Usuarios:         make([]UsuarioEventoVista, 0, len(e.Usuarios)),
	}
	for _, est := range e.Establecimientos {
		v.Establecimientos = append(v.Establecimientos, VistaEstablecimiento(est))
	}
	for _, u := range e.Usuarios {
		v.Usuarios = append(v.Usuarios, VistaUsuarioEvento(u))
	}
	return v
}

// ObtenerEstadoTenant devuelve el estado completo del tenant del contexto
// (para una cuenta de servicio, el de la petición: auth.ConTenantDeServicio).
// Bloquea la empresa como los comandos: el estado es consistente (ninguno
// queda a medias). Tenant inexistente → dominio.ErrNoEncontrado.
func (s *Servicio) ObtenerEstadoTenant(ctx context.Context) (EstadoTenant, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return EstadoTenant{}, err
	}
	var res EstadoTenant
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		res, err = leerEstado(ctx, tx, tid)
		return err
	})
	return res, err
}

func leerEstado(ctx context.Context, tx Tx, tid uuid.UUID) (EstadoTenant, error) {
	emp, err := tx.EmpresaParaActualizar(ctx, tid)
	if err != nil {
		return EstadoTenant{}, err
	}
	e := EstadoTenant{Empresa: emp}
	if e.Establecimientos, err = tx.Establecimientos(ctx); err != nil {
		return EstadoTenant{}, err
	}
	if e.Tasas, err = tx.Tasas(ctx); err != nil {
		return EstadoTenant{}, err
	}
	mods, err := tx.Modulos(ctx)
	if err != nil {
		return EstadoTenant{}, err
	}
	e.Modulos = dominio.Modulos{EstadoModulos: mods, Version: emp.VersionModulos}
	if e.Preferencias, err = tx.Preferencias(ctx); err != nil {
		return EstadoTenant{}, err
	}
	if e.Usuarios, err = tx.UsuariosEmpresa(ctx); err != nil {
		return EstadoTenant{}, err
	}
	return e, nil
}

// SolicitarSnapshots encola un OrganizacionSnapshot por tenant (ADR-015 §7):
// los de tenants o, vacío, todos. Un tenant que no existe →
// dominio.ErrNoEncontrado sin encolar nada. Cada tenant va en su propia
// transacción (con la empresa bloqueada): el evento lleva su estado
// completo y aggregateversion = versión de la empresa (decisión de T7).
// Devuelve los eventos encolados.
func (s *Servicio) SolicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error) {
	todos, err := s.repo.Tenants(ctx)
	if err != nil {
		return 0, err
	}
	if len(tenants) == 0 {
		tenants = todos
	}
	tenants = sinRepetir(tenants)
	for _, t := range tenants {
		if !slices.Contains(todos, t) {
			return 0, fmt.Errorf("tenant %s: %w", t, dominio.ErrNoEncontrado)
		}
	}
	n := 0
	for _, tid := range tenants {
		tctx := tenant.With(ctx, tid)
		err := s.repo.EnTx(tctx, func(tx Tx) error {
			e, err := leerEstado(tctx, tx, tid)
			if err != nil {
				return err
			}
			return tx.Publicar(tctx, Evento{Tipo: TipoOrganizacionSnapshot, Agregado: tid,
				Version: e.Empresa.Version, Data: VistaEstadoTenant(e)})
		})
		if err != nil {
			return n, fmt.Errorf("snapshot del tenant %s: %w", tid, err)
		}
		n++
	}
	return n, nil
}

func sinRepetir(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
