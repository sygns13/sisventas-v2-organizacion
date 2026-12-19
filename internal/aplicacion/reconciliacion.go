package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Reconciliación con el IdP (design §6.4, T7): tarea periódica del servicio
// y orgctl usuarios reconciliar.

const (
	// ActorReconciliador: actor de la auditoría y de actualizado_por (la
	// cuenta con la que el servicio lee el IdP).
	ActorReconciliador = "svc-organizacion"
	// AccionReconciliar: acción de la auditoría (ORG-R8).
	AccionReconciliar = "RECONCILIAR"
	// PendienteAntiguo: un alta PENDIENTE_IDP más vieja que esto quedó a
	// medias (la compensación no corrió o falló, design §6.2) y se cierra.
	// Muy por encima de PlazoIdP: no pisa un alta en curso.
	PendienteAntiguo = 15 * time.Minute
	// AltaFallida: clave de Reporte.Corregidos para las altas PENDIENTE_IDP
	// huérfanas cerradas (FALLIDO).
	AltaFallida = "alta_fallida"
)

// Diferencias que el reconciliador no resuelve: solo las reporta en el log y
// en la métrica (decisión de T7).
const (
	SinOrganizacion  = "organizacion_inexistente" // el tenant no tiene organización en el IdP
	MiembroSinPerfil = "miembro_sin_perfil"       // miembro de la organización sin fila en usuarios_empresa
	PerfilSinMiembro = "perfil_sin_miembro"       // usuario de la empresa que no es miembro de la organización
	RolDesconocido   = "rol_desconocido"          // grupo rol-* que no es un rol de empresa
	InactivoConRoles = "inactivo_con_roles"       // INACTIVO con grupos rol-* en la organización
	EmailDuplicado   = "email_duplicado"          // el email del IdP ya lo usa otro usuario de la empresa
	EmpresaSinOwner  = "sin_owner"                // ningún empresa-owner activo (ORG-R5)
	ErrorReconciliar = "error"                    // el IdP o la BD fallaron en ese tenant o usuario
)

// Diferencia sin resolver. Detalle nunca lleva email ni documento.
type Diferencia struct {
	Tenant  uuid.UUID
	Usuario string
	Tipo    string
	Detalle string
}

// Reporte de un ciclo de reconciliación.
type Reporte struct {
	Tenants int
	// Usuarios corregidos y, por campo (dominio.CampoRoles, CampoEstado,
	// CampoEmail), cuántos se corrigieron; AltaFallida: altas huérfanas
	// cerradas (no cuentan en Usuarios).
	Usuarios    int
	Corregidos  map[string]int
	SinResolver []Diferencia
}

func (r *Reporte) reportar(tid uuid.UUID, usuario, tipo, detalle string) {
	r.SinResolver = append(r.SinResolver, Diferencia{Tenant: tid, Usuario: usuario, Tipo: tipo, Detalle: detalle})
}

// Reconciliar compara los usuarios y roles de la organización de cada tenant
// en el IdP con usuarios_empresa (design §6.4): corrige roles, estado y
// email (dominio.UsuarioEmpresa.Conciliar) con auditoría y
// UsuarioEmpresaActualizado (UsuarioEmpresaDesactivado si queda INACTIVO) en
// la misma tx, recalcula mfa_requerido si cambian los roles (R48) y reporta
// lo que no sabe resolver. tenants vacío = todos; uno que no existe →
// dominio.ErrNoEncontrado. El fallo de un tenant se reporta y no detiene los
// demás.
func (s *Servicio) Reconciliar(ctx context.Context, tenants []uuid.UUID) (Reporte, error) {
	rep := Reporte{Corregidos: map[string]int{}}
	todos, err := s.repo.Tenants(ctx)
	if err != nil {
		return rep, err
	}
	if len(tenants) == 0 {
		tenants = todos
	}
	tenants = sinRepetir(tenants)
	for _, t := range tenants {
		if !slices.Contains(todos, t) {
			return rep, fmt.Errorf("tenant %s: %w", t, dominio.ErrNoEncontrado)
		}
	}
	for _, tid := range tenants {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if err := s.reconciliarTenant(tenant.With(ctx, tid), tid, &rep); err != nil {
			rep.reportar(tid, "", ErrorReconciliar, err.Error())
		}
		rep.Tenants++
	}
	return rep, nil
}

func (s *Servicio) reconciliarTenant(ctx context.Context, tid uuid.UUID, rep *Reporte) error {
	// Primero la BD (con las versiones) y después el IdP: si un comando
	// cambia un usuario entre las dos lecturas, su versión ya no coincide y
	// el usuario queda para el próximo ciclo (no se pisa el comando).
	var locales []UsuarioConciliable
	if err := s.repo.EnTx(ctx, func(tx Tx) error {
		var err error
		locales, err = tx.UsuariosConciliables(ctx)
		return err
	}); err != nil {
		return err
	}
	ictx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	miembros, err := s.idp.MiembrosOrganizacion(ictx, tid)
	cancel()
	if errors.Is(err, dominio.ErrNoEncontrado) {
		rep.reportar(tid, "", SinOrganizacion, "")
		return nil
	}
	if err != nil {
		return errIdP("miembros", err)
	}
	porID := make(map[string]dominio.MiembroIdP, len(miembros))
	for _, m := range miembros {
		porID[m.ID] = m
	}
	conocidos := map[string]bool{}
	pendientes := map[string]bool{} // emails de altas en curso (aún sin el sub)
	for _, l := range locales {
		conocidos[l.ID] = true
		if l.Estado == dominio.EstadoPendienteIdP {
			pendientes[strings.ToLower(l.Email)] = true
			if s.ahora().Sub(l.ActualizadoEn) > PendienteAntiguo {
				if err := s.cerrarAlta(ctx, l); err != nil {
					rep.reportar(tid, l.ID, ErrorReconciliar, err.Error())
				} else {
					rep.Corregidos[AltaFallida]++
				}
			}
			continue
		}
		m, ok := porID[l.ID]
		if !ok {
			rep.reportar(tid, l.ID, PerfilSinMiembro, l.Estado)
			continue
		}
		em, ok := s.estadoMiembro(ctx, tid, l, m, rep)
		if !ok {
			continue
		}
		if _, cambios := conciliable(l).Conciliar(em); len(cambios) == 0 {
			continue
		}
		cambios, err := s.corregir(ctx, tid, l, em, rep)
		if err != nil {
			rep.reportar(tid, l.ID, ErrorReconciliar, err.Error())
			continue
		}
		if len(cambios) > 0 {
			rep.Usuarios++
			for _, c := range cambios {
				rep.Corregidos[c]++
			}
		}
	}
	for _, m := range miembros {
		if !conocidos[m.ID] && !pendientes[strings.ToLower(m.Email)] {
			rep.reportar(tid, m.ID, MiembroSinPerfil, "")
		}
	}
	return s.verificarOwner(ctx, tid, rep)
}

// cerrarAlta resuelve un alta PENDIENTE_IDP huérfana como la compensación
// (design §6.2): borra el usuario del IdP si lo creó esta operación
// (creado_por_op) y marca el alta FALLIDO. A un usuario que ya existía (R58)
// no lo toca: si le quedó la membresía, el ciclo siguiente la reporta como
// miembro_sin_perfil.
func (s *Servicio) cerrarAlta(ctx context.Context, l UsuarioConciliable) error {
	ictx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	id, err := s.idp.BuscarPorEmail(ictx, l.Email)
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
	case err != nil:
		return errIdP("buscar", err)
	default:
		if err := s.idp.BorrarUsuarioCreado(ictx, id, l.ID); err != nil && !errors.Is(err, ErrOtraOperacion) {
			return errIdP("borrar", err)
		}
	}
	return s.repo.EnTx(ctx, func(tx Tx) error { return tx.MarcarUsuarioFallido(ctx, l.ID) })
}

// estadoMiembro arma lo que se compara del miembro; ok = false si no se
// pudo (ya reportado).
func (s *Servicio) estadoMiembro(ctx context.Context, tid uuid.UUID, l UsuarioConciliable, m dominio.MiembroIdP, rep *Reporte) (dominio.EstadoMiembro, bool) {
	roles, desconocidos := dominio.RolesConocidos(m.Roles)
	if len(desconocidos) > 0 {
		rep.reportar(tid, l.ID, RolDesconocido, "grupos rol-"+strings.Join(desconocidos, ", rol-"))
	}
	if l.Estado == dominio.EstadoInactivo && len(roles) > 0 {
		rep.reportar(tid, l.ID, InactivoConRoles, strings.Join(roles, ", "))
	}
	em := dominio.EstadoMiembro{Email: m.Email, Habilitado: m.Habilitado, Roles: roles}
	if l.Estado == dominio.EstadoInvitado && m.Habilitado {
		ictx, cancel := context.WithTimeout(ctx, s.plazoIdP)
		est, err := s.idp.EstadoUsuario(ictx, l.ID)
		cancel()
		if err != nil {
			rep.reportar(tid, l.ID, ErrorReconciliar, errIdP("estado", err).Error())
			return em, false
		}
		em.Pendiente = est.Pendiente
	}
	return em, true
}

func conciliable(l UsuarioConciliable) dominio.UsuarioEmpresa {
	return dominio.UsuarioEmpresa{ID: l.ID, Email: l.Email, Roles: l.Roles, Estado: l.Estado, Version: l.Version}
}

// corregir aplica la reconciliación de un usuario en su propia tx (bloquea
// empresa y usuario, como los comandos). Si su versión cambió desde la
// lectura, no hace nada (lo hizo un comando: próximo ciclo). Si el email del
// IdP ya lo usa otro usuario de la empresa, lo reporta y corrige el resto.
func (s *Servicio) corregir(ctx context.Context, tid uuid.UUID, l UsuarioConciliable, em dominio.EstadoMiembro, rep *Reporte) ([]string, error) {
	cambios, err := s.corregirTx(ctx, tid, l, em)
	if errors.Is(err, dominio.ErrDuplicado) && em.Email != "" {
		rep.reportar(tid, l.ID, EmailDuplicado, "")
		em.Email = ""
		cambios, err = s.corregirTx(ctx, tid, l, em)
	}
	return cambios, err
}

func (s *Servicio) corregirTx(ctx context.Context, tid uuid.UUID, l UsuarioConciliable, em dominio.EstadoMiembro) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	var cambios []string
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		cambios = nil
		if _, err := tx.EmpresaParaActualizar(ctx, tid); err != nil {
			return err
		}
		actual, err := tx.UsuarioParaActualizar(ctx, l.ID)
		if errors.Is(err, dominio.ErrNoEncontrado) {
			return nil
		}
		if err != nil {
			return err
		}
		if actual.Version != l.Version {
			return nil
		}
		nuevo, c := actual.Conciliar(em)
		if len(c) == 0 {
			return nil
		}
		if err := tx.GuardarUsuario(ctx, nuevo, ActorReconciliador); err != nil {
			return err
		}
		if slices.Contains(c, dominio.CampoRoles) {
			if err := s.sincronizarMfaUsuario(ctx, tx, l.ID); err != nil {
				return err
			}
		}
		tipo := TipoUsuarioEmpresaActualizado
		if nuevo.Estado == dominio.EstadoInactivo && actual.Estado != dominio.EstadoInactivo {
			tipo = TipoUsuarioEmpresaDesactivado
		}
		cambios = c
		return registrarUsuario(ctx, tx, ActorReconciliador, AccionReconciliar, &actual, nuevo, tipo)
	})
	return cambios, err
}

// verificarOwner reporta una empresa sin empresa-owner activo (ORG-R5), p.
// ej. porque se le quitó el grupo en la consola del IdP.
func (s *Servicio) verificarOwner(ctx context.Context, tid uuid.UUID, rep *Reporte) error {
	return s.repo.EnTx(ctx, func(tx Tx) error {
		n, err := tx.OwnersActivos(ctx)
		if err == nil && n == 0 {
			rep.reportar(tid, "", EmpresaSinOwner, "")
		}
		return err
	})
}
