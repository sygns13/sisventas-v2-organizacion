package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Actor: quien ejecuta el comando (principal del token): sub y roles en el
// tenant activo (IDN-R4).
type Actor struct {
	Sub   string
	Roles []string
}

// UsuarioCreado: resultado de POST /usuarios. YaRegistrado: el email ya
// existía en el realm y se agregó como miembro con correo de aviso (R58).
type UsuarioCreado struct {
	Usuario      dominio.UsuarioEmpresa
	YaRegistrado bool
}

// MsgDocumentoDuplicado: unicidad del documento en el tenant; el adaptador
// pg lo usa también cuando el índice único (segunda barrera) rechaza una
// carrera.
const MsgDocumentoDuplicado = "Ya existe un usuario de la empresa con ese documento."

// CrearUsuario aplica POST /usuarios (H-ORG-07, design §6.2):
//
//  1. tx: valida (datos, catálogo, establecimientos del tenant, IDN-R4) y
//     guarda el alta PENDIENTE_IDP con el id de la operación;
//  2. IdP, fuera de la tx: crea el usuario (o, si el email ya existe en el
//     realm, lo toma: R58), membresía, grupos rol-* e invitación;
//  3. tx: id = sub, estado, establecimientos, mfa_requerido, auditoría y
//     UsuarioEmpresaRegistrado.
//
// Si algo falla después de tocar el IdP, compensa: borra el usuario creado
// por esta operación (o quita la membresía y los grupos que agregó) y marca
// el alta FALLIDO. Un usuario existente recibe el correo de aviso después
// del commit.
func (s *Servicio) CrearUsuario(ctx context.Context, actor Actor, n dominio.UsuarioNuevo) (UsuarioCreado, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return UsuarioCreado{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	n = n.Normalizar()
	opID, err := s.nuevoID()
	if err != nil {
		return UsuarioCreado{}, fmt.Errorf("aplicacion: generar id: %w", err)
	}
	op := opID.String()
	var u dominio.UsuarioEmpresa
	var empresa string
	var totp bool
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		if err := validarUsuario(ctx, tx, actor, n.DatosUsuario, n.Validar, n.Email, ""); err != nil {
			return err
		}
		prefs, err := tx.Preferencias(ctx)
		if err != nil {
			return err
		}
		u = dominio.NuevoUsuario(op, n)
		empresa, totp = emp.RazonSocial, prefs.MfaObligatorioAdmins && dominio.EsAdministrador(u.Roles)
		return tx.InsertarUsuario(ctx, u, actor.Sub)
	})
	if err != nil {
		return UsuarioCreado{}, err
	}

	alta := altaIdP{s: s, tid: tid, op: op, u: u}
	res, err := alta.ejecutar(ctx, totp)
	if err != nil {
		return UsuarioCreado{}, alta.compensar(ctx, err)
	}
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		if _, err := tx.EmpresaParaActualizar(ctx, tid); err != nil {
			return err
		}
		if err := tx.ConfirmarUsuario(ctx, op, res, actor.Sub); err != nil {
			return err
		}
		if err := s.sincronizarMfaUsuario(ctx, tx, res.ID); err != nil {
			return err
		}
		return registrarUsuario(ctx, tx, actor.Sub, AccionCrear, nil, res, TipoUsuarioEmpresaRegistrado)
	})
	if err != nil {
		return UsuarioCreado{}, alta.compensar(ctx, err)
	}
	if alta.ya {
		s.avisar(ctx, res.Email, empresa)
	}
	return UsuarioCreado{Usuario: res, YaRegistrado: alta.ya}, nil
}

// altaIdP: pasos del alta en el IdP y lo que hay que deshacer si fallan.
type altaIdP struct {
	s   *Servicio
	tid uuid.UUID
	op  string
	u   dominio.UsuarioEmpresa

	id         string // sub en el IdP ("" si no se llegó a crear ni a encontrar)
	ya         bool   // el email ya existía en el realm (R58)
	miembro    bool   // esta operación agregó la membresía
	habilitado bool   // esta operación habilitó al usuario existente
}

func (a *altaIdP) ejecutar(ctx context.Context, totp bool) (dominio.UsuarioEmpresa, error) {
	idp := a.s.idp
	faltan, err := idp.RolesSinGrupo(ctx, a.tid, a.u.Roles)
	if err != nil {
		return dominio.UsuarioEmpresa{}, errIdP("roles", err)
	}
	if len(faltan) > 0 {
		return dominio.UsuarioEmpresa{}, rolesSinGrupo(faltan)
	}
	a.id, err = idp.CrearUsuario(ctx, UsuarioIdP{
		Email: a.u.Email, Nombres: a.u.Nombres, Apellidos: a.u.Apellidos, Op: a.op, MfaRequerido: totp,
	})
	if errors.Is(err, ErrEmailEnIdP) {
		a.ya = true
		a.id, err = idp.BuscarPorEmail(ctx, a.u.Email)
	}
	if err != nil {
		a.id = ""
		return dominio.UsuarioEmpresa{}, errIdP("crear usuario", err)
	}
	estado := dominio.EstadoInvitado
	if a.ya {
		est, err := idp.EstadoUsuario(ctx, a.id)
		if err != nil {
			return dominio.UsuarioEmpresa{}, errIdP("estado", err)
		}
		// Deshabilitado solo queda quien se desactivó en todas sus empresas
		// (sin grupos en ellas): habilitarlo no le da acceso a otra empresa.
		if !est.Habilitado {
			if err := idp.Habilitar(ctx, a.id, true); err != nil {
				return dominio.UsuarioEmpresa{}, errIdP("habilitar", err)
			}
			a.habilitado = true
		}
		if !est.Pendiente {
			estado = dominio.EstadoActivo
		}
	}
	empresas, err := idp.EmpresasDelUsuario(ctx, a.id)
	if err != nil {
		return dominio.UsuarioEmpresa{}, errIdP("empresas", err)
	}
	if !slices.Contains(empresas, a.tid) {
		if err := idp.AgregarMiembro(ctx, a.tid, a.id); err != nil {
			return dominio.UsuarioEmpresa{}, errIdP("membresía", err)
		}
		a.miembro = true
	}
	if err := idp.CambiarRoles(ctx, a.tid, a.id, a.u.Roles, nil); err != nil {
		return dominio.UsuarioEmpresa{}, errIdP("roles", err)
	}
	if !a.ya {
		if err := idp.EnviarInvitacion(ctx, a.id, totp); err != nil {
			return dominio.UsuarioEmpresa{}, errIdP("invitación", err)
		}
	}
	res := a.u
	res.ID, res.Estado = a.id, estado
	return res, nil
}

// compensar deshace lo hecho en el IdP y marca el alta FALLIDO (design
// §6.2). Corre aunque el contexto del comando haya vencido. Si la
// compensación falla, lo registra: el reconciliador (T7) resuelve los
// PENDIENTE_IDP huérfanos. Devuelve causa.
func (a *altaIdP) compensar(ctx context.Context, causa error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.s.plazoIdP)
	defer cancel()
	idp := a.s.idp
	var errs []error
	switch {
	case a.id == "":
	case !a.ya:
		errs = append(errs, idp.BorrarUsuarioCreado(ctx, a.id, a.op))
	default:
		if a.miembro {
			errs = append(errs, idp.CambiarRoles(ctx, a.tid, a.id, nil, a.u.Roles), idp.QuitarMiembro(ctx, a.tid, a.id))
		}
		if a.habilitado {
			errs = append(errs, idp.Habilitar(ctx, a.id, false))
		}
	}
	errs = append(errs, a.s.repo.EnTx(ctx, func(tx Tx) error { return tx.MarcarUsuarioFallido(ctx, a.op) }))
	if err := errors.Join(errs...); err != nil {
		slog.ErrorContext(ctx, "compensación del alta de usuario incompleta", slog.String("op", a.op),
			slog.Any("causa", causa), slog.Any("error", err))
	}
	return causa
}

// ModificarUsuario aplica PUT /usuarios/{id}: perfil, roles (diferencia en
// los grupos de la organización, R54) y establecimientos. Roles por encima
// del actor → 403 (IDN-R4); quitar el rol al último owner activo → 422
// (ORG-R5). Si cambian los roles, recalcula mfa_requerido (R48).
func (s *Servicio) ModificarUsuario(ctx context.Context, actor Actor, id string, version int, d dominio.DatosUsuario) (dominio.UsuarioEmpresa, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.UsuarioEmpresa{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	d = d.Normalizar()
	var res dominio.UsuarioEmpresa
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := usuarioDestino(ctx, tx, tid, actor, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		if err := validarUsuario(ctx, tx, actor, d, d.Validar, "", id); err != nil {
			return err
		}
		nuevo := actual.Modificar(d)
		if err := s.validarOwner(ctx, tx, actual, nuevo, "roles"); err != nil {
			return err
		}
		if err := tx.GuardarUsuario(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		agregar, quitar := dominio.DiferenciaRoles(actual.Roles, nuevo.Roles)
		if len(agregar)+len(quitar) > 0 {
			// Un usuario inactivo no tiene grupos en esta empresa: activar los pone.
			if actual.Estado != dominio.EstadoInactivo {
				if err := s.cambiarRoles(ctx, tid, id, agregar, quitar); err != nil {
					return err
				}
			}
			if err := s.sincronizarMfaUsuario(ctx, tx, id); err != nil {
				return err
			}
		}
		res = nuevo
		return registrarUsuario(ctx, tx, actor.Sub, AccionModificar, &actual, nuevo, TipoUsuarioEmpresaActualizado)
	})
	return res, err
}

// DesactivarUsuario aplica POST /usuarios/{id}/desactivar: quita sus grupos
// rol-* de esta organización y, si es su única empresa, lo deshabilita en el
// IdP y cierra sus sesiones (decisión de T6: un usuario de varias empresas
// sigue entrando a las otras). No a sí mismo ni al último owner activo
// (422). Idempotente.
func (s *Servicio) DesactivarUsuario(ctx context.Context, actor Actor, id string) error {
	tid, err := tenantDe(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := usuarioDestino(ctx, tx, tid, actor, id)
		if err != nil {
			return err
		}
		if id == actor.Sub {
			return dominio.Validacion("activo", "No puede desactivarse a sí mismo.")
		}
		nuevo, cambio := actual.ConEstado(dominio.EstadoInactivo)
		if !cambio {
			return nil
		}
		if err := s.validarOwner(ctx, tx, actual, nuevo, "activo"); err != nil {
			return err
		}
		if err := tx.GuardarUsuario(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		if err := s.cambiarRoles(ctx, tid, id, nil, actual.Roles); err != nil {
			return err
		}
		empresas, err := s.idp.EmpresasDelUsuario(ctx, id)
		if err != nil {
			return errIdP("empresas", err)
		}
		if !slices.ContainsFunc(empresas, func(e uuid.UUID) bool { return e != tid }) {
			if err := s.idp.Habilitar(ctx, id, false); err != nil {
				return errIdP("deshabilitar", err)
			}
			if err := s.idp.CerrarSesiones(ctx, id); err != nil {
				return errIdP("cerrar sesiones", err)
			}
		}
		return registrarUsuario(ctx, tx, actor.Sub, AccionDesactivar, &actual, nuevo, TipoUsuarioEmpresaDesactivado)
	})
}

// ActivarUsuario aplica POST /usuarios/{id}/activar: lo habilita en el IdP
// si estaba deshabilitado y le devuelve sus grupos rol-*. Queda INVITADO si
// no completó la invitación, si no ACTIVO. Idempotente.
func (s *Servicio) ActivarUsuario(ctx context.Context, actor Actor, id string) error {
	tid, err := tenantDe(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := usuarioDestino(ctx, tx, tid, actor, id)
		if err != nil {
			return err
		}
		if actual.Estado != dominio.EstadoInactivo {
			return nil
		}
		est, err := s.idp.EstadoUsuario(ctx, id)
		if err != nil {
			return errIdP("estado", err)
		}
		estado := dominio.EstadoActivo
		if est.Pendiente {
			estado = dominio.EstadoInvitado
		}
		nuevo, _ := actual.ConEstado(estado)
		if err := tx.GuardarUsuario(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		if err := s.cambiarRoles(ctx, tid, id, actual.Roles, nil); err != nil {
			return err
		}
		if !est.Habilitado {
			if err := s.idp.Habilitar(ctx, id, true); err != nil {
				return errIdP("habilitar", err)
			}
		}
		return registrarUsuario(ctx, tx, actor.Sub, AccionActivar, &actual, nuevo, TipoUsuarioEmpresaActualizado)
	})
}

// ReenviarInvitacion aplica POST /usuarios/{id}/reenviar-invitacion: solo a
// un usuario INVITADO (si no, 422). Auditada.
func (s *Servicio) ReenviarInvitacion(ctx context.Context, actor Actor, id string) error {
	return s.accionAuditada(ctx, actor, id, AccionReenviarInvitacion, func(ctx context.Context, tx Tx, u dominio.UsuarioEmpresa) error {
		if u.Estado != dominio.EstadoInvitado {
			return dominio.Validacion("estado", "Solo se reenvía la invitación a un usuario INVITADO.")
		}
		totp, err := tx.MfaRequerido(ctx, id)
		if err != nil {
			return err
		}
		return errIdP("invitación", s.idp.EnviarInvitacion(ctx, id, totp))
	})
}

// RestablecerMfa aplica POST /usuarios/{id}/restablecer-mfa: borra su OTP y
// le exige configurarlo de nuevo (02 H-IDN-09). Auditada.
func (s *Servicio) RestablecerMfa(ctx context.Context, actor Actor, id string) error {
	return s.accionAuditada(ctx, actor, id, AccionRestablecerMfa, func(ctx context.Context, _ Tx, _ dominio.UsuarioEmpresa) error {
		return errIdP("restablecer OTP", s.idp.RestablecerOTP(ctx, id))
	})
}

// accionAuditada: acción en el IdP sobre un usuario del tenant que no
// cambia su perfil (sin versión ni evento), auditada en la misma tx (si el
// IdP falla, la auditoría se deshace: 503).
func (s *Servicio) accionAuditada(ctx context.Context, actor Actor, id, accion string,
	fn func(ctx context.Context, tx Tx, u dominio.UsuarioEmpresa) error) error {
	tid, err := tenantDe(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.plazoIdP)
	defer cancel()
	return s.repo.EnTx(ctx, func(tx Tx) error {
		u, err := usuarioDestino(ctx, tx, tid, actor, id)
		if err != nil {
			return err
		}
		if err := fn(ctx, tx, u); err != nil {
			return err
		}
		return tx.Auditar(ctx, Auditoria{Actor: actor.Sub, Accion: accion, Entidad: EntidadUsuario, EntidadID: id,
			Despues: VistaUsuario(u)})
	})
}

// usuarioDestino bloquea la empresa y el usuario del tenant (R47: el destino
// es del tenant antes de llamar al IdP; de otro tenant o en alta → 404) y
// exige que sus roles actuales no superen los del actor (IDN-R4, 403).
func usuarioDestino(ctx context.Context, tx Tx, tid uuid.UUID, actor Actor, id string) (dominio.UsuarioEmpresa, error) {
	if _, err := tx.EmpresaParaActualizar(ctx, tid); err != nil {
		return dominio.UsuarioEmpresa{}, err
	}
	u, err := tx.UsuarioParaActualizar(ctx, id)
	if err != nil {
		return dominio.UsuarioEmpresa{}, err
	}
	if !u.Visible() {
		return dominio.UsuarioEmpresa{}, dominio.ErrNoEncontrado
	}
	if err := dominio.ValidarRolesAsignables(actor.Roles, u.Roles); err != nil {
		return dominio.UsuarioEmpresa{}, err
	}
	return u, nil
}

// validarUsuario: datos (422), catálogo y establecimientos del tenant; luego
// IDN-R4 (403), email ya usado en la empresa (409) y documento único (422).
// email "" (modificación) no se compara.
func validarUsuario(ctx context.Context, tx Tx, actor Actor, d dominio.DatosUsuario,
	validar func(*dominio.TipoDocumento) dominio.Errores, email, excluir string) error {
	var td *dominio.TipoDocumento
	if d.TipoDocumento != nil {
		var err error
		if td, err = tx.TipoDocumento(ctx, *d.TipoDocumento); err != nil {
			return err
		}
	}
	errs := validar(td)
	if ids := d.Establecimientos.IDs; len(ids) > 0 && errs["establecimientos"] == nil {
		existen, err := tx.EstablecimientosExistentes(ctx, ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !slices.Contains(existen, id) {
				errs.Agregar("establecimientos", "No existe el establecimiento "+id.String()+".")
			}
		}
	}
	if err := errs.Err(); err != nil {
		return err
	}
	if err := dominio.ValidarRolesAsignables(actor.Roles, d.Roles); err != nil {
		return err
	}
	dup, err := tx.UsuarioDuplicado(ctx, email, d.TipoDocumento, d.NumeroDocumento, excluir)
	switch {
	case err != nil:
		return err
	case dup.Email:
		return fmt.Errorf("%w: el email ya es usuario de esta empresa", dominio.ErrDuplicado)
	case dup.Documento:
		return dominio.Validacion("numeroDocumento", MsgDocumentoDuplicado)
	}
	return nil
}

// validarOwner aplica ORG-R5 si el cambio le quita a la empresa un owner
// activo.
func (s *Servicio) validarOwner(ctx context.Context, tx Tx, antes, despues dominio.UsuarioEmpresa, campo string) error {
	if !antes.OwnerActivo() || despues.OwnerActivo() {
		return nil
	}
	n, err := tx.OwnersActivos(ctx)
	if err != nil {
		return err
	}
	return dominio.ValidarUltimoOwner(antes, despues, n, campo)
}

// cambiarRoles: grupos rol-* de la organización (R54). Un rol sin grupo → 422.
func (s *Servicio) cambiarRoles(ctx context.Context, tid uuid.UUID, id string, agregar, quitar []string) error {
	if len(agregar) > 0 {
		faltan, err := s.idp.RolesSinGrupo(ctx, tid, agregar)
		if err != nil {
			return errIdP("roles", err)
		}
		if len(faltan) > 0 {
			return rolesSinGrupo(faltan)
		}
	}
	return errIdP("roles", s.idp.CambiarRoles(ctx, tid, id, agregar, quitar))
}

// sincronizarMfaUsuario recalcula mfa_requerido del usuario con lo guardado
// en esta tx (R48, R54: owner/admin en alguna empresa con MFA).
func (s *Servicio) sincronizarMfaUsuario(ctx context.Context, tx Tx, id string) error {
	requerido, err := tx.MfaRequerido(ctx, id)
	if err != nil {
		return err
	}
	return errIdP("mfa_requerido", s.idp.FijarMfaRequerido(ctx, id, requerido))
}

// avisar envía el correo de aviso (R58) después del commit; su fallo solo se
// registra (el alta ya está hecha).
func (s *Servicio) avisar(ctx context.Context, email, empresa string) {
	if s.notificador == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.plazoIdP)
	defer cancel()
	if err := s.notificador.AvisarAltaEmpresa(ctx, email, empresa); err != nil {
		slog.WarnContext(ctx, "no se envió el correo de aviso de alta en la empresa", slog.Any("error", err))
	}
}

// errIdP traduce un error del IdP: falta de grupo → 422 en roles; el resto
// → ErrIdentidad (503). nil → nil.
func errIdP(operacion string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrRolSinGrupo):
		return dominio.Validacion("roles", "Un rol no está habilitado en la empresa (falta su grupo en el IdP).")
	}
	return fmt.Errorf("%w: %s: %w", ErrIdentidad, operacion, err)
}

func rolesSinGrupo(roles []string) error {
	return dominio.Validacion("roles", "No está habilitado en la empresa (falta su grupo en el IdP): "+
		strings.Join(roles, ", ")+".")
}

func registrarUsuario(ctx context.Context, tx Tx, actor, accion string, antes *dominio.UsuarioEmpresa, despues dominio.UsuarioEmpresa, tipo string) error {
	var vAntes any
	if antes != nil {
		vAntes = VistaUsuario(*antes)
	}
	if err := tx.Auditar(ctx, Auditoria{
		Actor: actor, Accion: accion, Entidad: EntidadUsuario, EntidadID: despues.ID, Antes: vAntes, Despues: VistaUsuario(despues),
	}); err != nil {
		return err
	}
	agregado, err := uuid.Parse(despues.ID)
	if err != nil {
		return fmt.Errorf("aplicacion: id de usuario no es UUID (sub del IdP): %w", err)
	}
	return tx.Publicar(ctx, Evento{Tipo: tipo, Agregado: agregado, Version: despues.Version, Data: VistaUsuarioEvento(despues)})
}
