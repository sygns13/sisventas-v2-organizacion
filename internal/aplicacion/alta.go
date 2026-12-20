package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Alta de empresa (orgctl empresa crear; H-ORG-02, design §6.1). Corre en la
// CLI con el rol organizacion_plataforma (BYPASSRLS, nunca en el servicio) y
// la cuenta svc-organizacion; el operador es un platform-admin (R153).

// TipoEmpresaRegistrada: evento del alta (con seriesIniciales, R187).
const TipoEmpresaRegistrada = "pe.sisventas.organizacion.EmpresaRegistrada.v1"

// Errores del alta.
var (
	// ErrEmpresaExistente: ya hay una empresa con ese RUC que no dio de alta
	// orgctl (p. ej. la migración, 03 T10): no se toca.
	ErrEmpresaExistente = errors.New("alta: ya existe una empresa con ese RUC fuera de orgctl")
	// ErrAltaDistinta: hay un alta en curso de ese RUC con otro dueño.
	ErrAltaDistinta = errors.New("alta: hay un alta en curso de ese RUC con otro dueño")
	// ErrOrganizacionAjena: el RUC ya es de otra organización del IdP, o el
	// alias del tenant es de una organización con otro RUC.
	ErrOrganizacionAjena = errors.New("alta: la organización del IdP no corresponde a este RUC")
	// ErrAltaOcupada: otra ejecución de orgctl está dando de alta ese RUC.
	ErrAltaOcupada = errors.New("alta: otra ejecución está dando de alta ese RUC")
)

// AvanceAlta: fila de altas_empresa.
type AvanceAlta struct {
	RUC     string
	Paso    string
	Estado  string
	Detalle DetalleAlta
}

// DetalleAlta: lo necesario para reanudar (columna detalle, jsonb). Solo la
// lee el rol de plataforma.
type DetalleAlta struct {
	TenantID uuid.UUID         `json:"tenantId"`
	Op       string            `json:"op"`    // creado_por_op del dueño en el IdP
	Actor    string            `json:"actor"` // sub del platform-admin que la inició
	KcOrgID  string            `json:"kcOrgId,omitempty"`
	Dueno    dominio.DuenoAlta `json:"dueno"`
	// Del paso DUENO_IDP.
	DuenoID           string `json:"duenoId,omitempty"`
	DuenoYaRegistrado bool   `json:"duenoYaRegistrado,omitempty"`
	DuenoEstado       string `json:"duenoEstado,omitempty"`
}

// RepositorioAlta: BD con el rol organizacion_plataforma. Las lecturas van
// por RUC o id explícitos (BYPASSRLS: nunca una consulta "del tenant").
type RepositorioAlta interface {
	// ConBloqueo ejecuta fn con un advisory lock del RUC; false si otra
	// ejecución lo tiene.
	ConBloqueo(ctx context.Context, ruc string, fn func(ctx context.Context) error) (bool, error)
	// Avance: fila de altas_empresa; nil si no hay.
	Avance(ctx context.Context, ruc string) (*AvanceAlta, error)
	// EmpresaPorRUC: id de la empresa; dominio.ErrNoEncontrado si no hay.
	EmpresaPorRUC(ctx context.Context, ruc string) (uuid.UUID, error)
	// Empresa por id (reanudación).
	Empresa(ctx context.Context, id uuid.UUID) (dominio.Empresa, error)
	ExisteUbigeo(ctx context.Context, ubigeo string) (bool, error)
	// EnTx abre una transacción con el tenant tid en el contexto (outbox).
	EnTx(ctx context.Context, tid uuid.UUID, fn func(tx TxAlta) error) error
}

// TxAlta: escrituras del alta, siempre con el tenant de EnTx.
type TxAlta interface {
	InsertarEmpresa(ctx context.Context, e dominio.Empresa, actor string) error
	FijarOrganizacion(ctx context.Context, empresa uuid.UUID, kcOrgID string) error
	InsertarEstablecimiento(ctx context.Context, e dominio.Establecimiento, actor string) error
	InsertarTasa(ctx context.Context, t dominio.TasaImpuesto, actor string) error
	GuardarModulos(ctx context.Context, e dominio.EstadoModulos, actor string) error
	GuardarPreferencias(ctx context.Context, p dominio.Preferencias, actor string) error
	InsertarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error
	// GuardarAvance inserta o actualiza la fila de altas_empresa.
	GuardarAvance(ctx context.Context, a AvanceAlta) error
	Auditar(ctx context.Context, a Auditoria) error
	Publicar(ctx context.Context, e Evento) error
}

// OrganizacionIdP: organización del realm (alias = tenant_id, R46).
type OrganizacionIdP struct {
	ID     string
	Alias  string
	Nombre string
	RUC    string
}

// IdentidadAlta: lo que el alta necesita del IdP además de IdentidadPort.
type IdentidadAlta interface {
	IdentidadPort
	// OrganizacionPorRUC: la organización con el atributo ruc;
	// dominio.ErrNoEncontrado si no hay; ErrOrganizacionAjena si hay más de una.
	OrganizacionPorRUC(ctx context.Context, ruc string) (OrganizacionIdP, error)
	// OrganizacionPorAlias: dominio.ErrNoEncontrado si no hay.
	OrganizacionPorAlias(ctx context.Context, alias string) (OrganizacionIdP, error)
	// CrearOrganizacion crea la organización (alias, nombre, atributos ruc y
	// mfa_obligatorio_admins) y devuelve su id.
	CrearOrganizacion(ctx context.Context, o OrganizacionIdP, mfaAdmins bool) (string, error)
	// AsegurarGruposRol crea los grupos rol-<rol> que falten en la
	// organización, cada uno con su rol de sisventas-api (R54).
	AsegurarGruposRol(ctx context.Context, tenantID uuid.UUID, roles []string) error
	// OperacionDeUsuario: atributo creado_por_op del usuario ("" si no tiene).
	OperacionDeUsuario(ctx context.Context, id string) (string, error)
}

// ResultadoAlta: lo que orgctl informa.
type ResultadoAlta struct {
	TenantID          uuid.UUID
	KcOrgID           string
	DuenoID           string
	DuenoYaRegistrado bool
	// YaCompleta: el alta ya estaba terminada (repetir no hace nada).
	YaCompleta bool
	// Reanudada: continuó un alta que se había cortado (paso de partida).
	Reanudada  bool
	PasoInicio string
	// OrganizacionPrevia: reutilizó la organización de task empresa:agregar (R159).
	OrganizacionPrevia bool
}

// Alta orquesta orgctl empresa crear.
type Alta struct {
	repo        RepositorioAlta
	idp         IdentidadAlta
	notificador Notificador
	nuevoID     func() (uuid.UUID, error)
	ahora       func() time.Time
	plazoIdP    time.Duration
}

// NuevaAlta crea el caso de uso. Reutiliza las opciones de Servicio (reloj,
// notificador, plazo del IdP).
func NuevaAlta(repo RepositorioAlta, idp IdentidadAlta, opts ...Opcion) *Alta {
	s := NuevoServicio(nil, idp, opts...)
	return &Alta{repo: repo, idp: idp, notificador: s.notificador, nuevoID: s.nuevoID, ahora: s.ahora, plazoIdP: s.plazoIdP}
}

// Crear ejecuta o reanuda el alta, idempotente por RUC. actor: sub del
// platform-admin. Errores de datos → *dominio.ErrValidacion (campos con
// nombre de flag); del IdP → ErrIdentidad.
func (a *Alta) Crear(ctx context.Context, actor string, s dominio.SolicitudAlta) (ResultadoAlta, error) {
	s = s.Normalizar()
	errs := s.Validar()
	if errs["ubigeo"] == nil {
		ok, err := a.repo.ExisteUbigeo(ctx, s.Ubigeo)
		if err != nil {
			return ResultadoAlta{}, err
		}
		if !ok {
			errs.Agregar("ubigeo", "No existe en el catálogo de ubigeo.")
		}
	}
	if err := errs.Err(); err != nil {
		return ResultadoAlta{}, err
	}
	var res ResultadoAlta
	ok, err := a.repo.ConBloqueo(ctx, s.RUC, func(ctx context.Context) error {
		var err error
		res, err = a.crear(ctx, actor, s)
		return err
	})
	if err == nil && !ok {
		err = ErrAltaOcupada
	}
	return res, err
}

func (a *Alta) crear(ctx context.Context, actor string, s dominio.SolicitudAlta) (ResultadoAlta, error) {
	av, err := a.repo.Avance(ctx, s.RUC)
	if err != nil {
		return ResultadoAlta{}, err
	}
	res := ResultadoAlta{}
	switch {
	case av == nil:
		if av, err = a.datos(ctx, actor, s, &res); err != nil {
			return ResultadoAlta{}, err
		}
	case av.Estado == dominio.AltaCompletada:
		return ResultadoAlta{TenantID: av.Detalle.TenantID, KcOrgID: av.Detalle.KcOrgID, DuenoID: av.Detalle.DuenoID,
			DuenoYaRegistrado: av.Detalle.DuenoYaRegistrado, YaCompleta: true}, nil
	case !mismoEmail(av.Detalle.Dueno.Email, s.Dueno.Email):
		return ResultadoAlta{}, ErrAltaDistinta
	default:
		res.Reanudada, res.PasoInicio = true, av.Paso
	}
	res.TenantID = av.Detalle.TenantID
	emp, err := a.repo.Empresa(ctx, av.Detalle.TenantID)
	if err != nil {
		return ResultadoAlta{}, err
	}
	pasos := []struct {
		paso string
		fn   func(context.Context, *AvanceAlta, dominio.Empresa) error
	}{
		{dominio.PasoOrgIdP, a.organizacion},
		{dominio.PasoGrupos, a.grupos},
		{dominio.PasoDuenoIdP, a.duenoIdP},
		{dominio.PasoInvitado, a.invitar},
		{dominio.PasoCompleta, a.completar},
	}
	for _, p := range pasos {
		if dominio.PasoHecho(av.Paso, p.paso) {
			continue
		}
		if err := p.fn(ctx, av, emp); err != nil {
			return ResultadoAlta{}, fmt.Errorf("alta, paso %s: %w", p.paso, err)
		}
	}
	res.KcOrgID, res.DuenoID, res.DuenoYaRegistrado = av.Detalle.KcOrgID, av.Detalle.DuenoID, av.Detalle.DuenoYaRegistrado
	if res.DuenoYaRegistrado {
		a.avisar(ctx, av.Detalle.Dueno.Email, emp.RazonSocial)
	}
	return res, nil
}

func mismoEmail(a, b string) bool { return strings.EqualFold(dominio.Recortar(a), dominio.Recortar(b)) }

// datos: paso DATOS. Antes de generar el tenant_id busca la organización por
// ruc (task empresa:agregar, R159). Una tx: empresa, establecimiento 0000,
// IGV, módulos, preferencias, auditoría, eventos y altas_empresa.
func (a *Alta) datos(ctx context.Context, actor string, s dominio.SolicitudAlta, res *ResultadoAlta) (*AvanceAlta, error) {
	if _, err := a.repo.EmpresaPorRUC(ctx, s.RUC); err == nil {
		return nil, ErrEmpresaExistente
	} else if !errors.Is(err, dominio.ErrNoEncontrado) {
		return nil, err
	}
	det := DetalleAlta{Actor: actor, Dueno: s.Dueno}
	ictx, cancel := context.WithTimeout(ctx, a.plazoIdP)
	org, err := a.idp.OrganizacionPorRUC(ictx, s.RUC)
	cancel()
	switch {
	case err == nil:
		tid, e := uuid.Parse(org.Alias)
		if e != nil {
			return nil, fmt.Errorf("%w: alias %q no es un tenant_id", ErrOrganizacionAjena, org.Alias)
		}
		det.TenantID, det.KcOrgID, res.OrganizacionPrevia = tid, org.ID, true
	case errors.Is(err, dominio.ErrNoEncontrado):
		if det.TenantID, err = a.nuevoID(); err != nil {
			return nil, err
		}
	case errors.Is(err, ErrOrganizacionAjena):
		return nil, err
	default:
		return nil, errIdP("organización por ruc", err)
	}
	op, err := a.nuevoID()
	if err != nil {
		return nil, err
	}
	det.Op = op.String()
	idEst, err := a.nuevoID()
	if err != nil {
		return nil, err
	}
	idTasa, err := a.nuevoID()
	if err != nil {
		return nil, err
	}
	sem := dominio.NuevaSemilla(det.TenantID, idEst, idTasa, dominio.HoyLima(a.ahora()), s)
	av := &AvanceAlta{RUC: s.RUC, Paso: dominio.PasoDatos, Estado: dominio.AltaEnCurso, Detalle: det}
	err = a.enTx(ctx, det.TenantID, func(ctx context.Context, tx TxAlta) error {
		if err := tx.InsertarEmpresa(ctx, sem.Empresa, actor); err != nil {
			return err
		}
		if err := tx.InsertarEstablecimiento(ctx, sem.Principal, actor); err != nil {
			return err
		}
		if err := tx.InsertarTasa(ctx, sem.TasaIGV, actor); err != nil {
			return err
		}
		if err := tx.GuardarModulos(ctx, sem.Modulos.EstadoModulos, actor); err != nil {
			return err
		}
		if err := tx.GuardarPreferencias(ctx, sem.Preferencias, actor); err != nil {
			return err
		}
		if err := sembrarEventos(ctx, tx, actor, sem); err != nil {
			return err
		}
		return tx.GuardarAvance(ctx, *av)
	})
	if err != nil {
		return nil, err
	}
	return av, nil
}

// EmpresaRegistradaVista: data de EmpresaRegistrada.
type EmpresaRegistradaVista struct {
	EmpresaVista
	SeriesIniciales []dominio.SerieInicial `json:"seriesIniciales"`
}

// sembrarEventos audita (CREAR) y publica el estado completo de cada
// agregado sembrado (H-ORG-02: EmpresaRegistrada y los eventos de cada
// agregado).
func sembrarEventos(ctx context.Context, tx TxAlta, actor string, s dominio.SemillaAlta) error {
	tid := s.Empresa.ID
	reg := []struct {
		entidad, id string
		despues     any
		ev          Evento
	}{
		{EntidadEmpresa, tid.String(), VistaEmpresa(s.Empresa), Evento{Tipo: TipoEmpresaRegistrada, Agregado: tid,
			Version: s.Empresa.Version, Data: EmpresaRegistradaVista{EmpresaVista: VistaEmpresa(s.Empresa), SeriesIniciales: s.Series}}},
		{EntidadEstablecimiento, s.Principal.ID.String(), VistaEstablecimiento(s.Principal), Evento{Tipo: TipoEstablecimientoActualizado,
			Agregado: s.Principal.ID, Version: s.Principal.Version, Data: VistaEstablecimiento(s.Principal)}},
		{EntidadTasaImpuesto, s.TasaIGV.ID.String(), VistaTasa(s.TasaIGV), Evento{Tipo: TipoTasasImpuestoActualizadas,
			Agregado: tid, Version: s.Empresa.VersionTasas, Data: VistaTasas([]dominio.TasaImpuesto{s.TasaIGV})}},
		{EntidadModulos, tid.String(), VistaModulos(s.Modulos), Evento{Tipo: TipoModulosEmpresaActualizados, Agregado: tid,
			Version: s.Modulos.Version, Data: ModulosEventoVista{Modulos: VistaModulos(s.Modulos), RequiereAjusteInicial: s.Modulos.Inventario}}},
		{EntidadPreferencias, tid.String(), VistaPreferencias(s.Preferencias), Evento{Tipo: TipoConfiguracionActualizada,
			Agregado: tid, Version: s.Preferencias.Version, Data: VistaPreferencias(s.Preferencias)}},
	}
	for _, r := range reg {
		if err := tx.Auditar(ctx, Auditoria{Actor: actor, Accion: AccionCrear, Entidad: r.entidad, EntidadID: r.id,
			Despues: r.despues}); err != nil {
			return err
		}
		if err := tx.Publicar(ctx, r.ev); err != nil {
			return err
		}
	}
	return nil
}

// enTx: EnTx con el tenant en el contexto de las escrituras (outbox,
// auditoría y RLS lo leen de ahí).
func (a *Alta) enTx(ctx context.Context, tid uuid.UUID, fn func(ctx context.Context, tx TxAlta) error) error {
	ctx = tenant.With(ctx, tid)
	return a.repo.EnTx(ctx, tid, func(tx TxAlta) error { return fn(ctx, tx) })
}

// avance guarda el paso (y el detalle) en su propia transacción.
func (a *Alta) avance(ctx context.Context, av *AvanceAlta, paso string) error {
	sig := *av
	sig.Paso = paso
	if err := a.enTx(ctx, av.Detalle.TenantID, func(ctx context.Context, tx TxAlta) error { return tx.GuardarAvance(ctx, sig) }); err != nil {
		return err
	}
	*av = sig
	return nil
}

// organizacion: paso ORG_IDP. Busca por alias (reanudación tras crearla) y
// por ruc; si no hay, la crea. Guarda kc_org_id en empresas.
func (a *Alta) organizacion(ctx context.Context, av *AvanceAlta, emp dominio.Empresa) error {
	ictx, cancel := context.WithTimeout(ctx, a.plazoIdP)
	defer cancel()
	alias := av.Detalle.TenantID.String()
	org, err := a.idp.OrganizacionPorAlias(ictx, alias)
	switch {
	case err == nil:
		if org.RUC != emp.RUC {
			return fmt.Errorf("%w: la organización %s tiene ruc %q", ErrOrganizacionAjena, alias, org.RUC)
		}
	case errors.Is(err, dominio.ErrNoEncontrado):
		otra, err := a.idp.OrganizacionPorRUC(ictx, emp.RUC)
		switch {
		case err == nil:
			return fmt.Errorf("%w: el ruc es de la organización %s", ErrOrganizacionAjena, otra.Alias)
		case errors.Is(err, ErrOrganizacionAjena):
			return err
		case !errors.Is(err, dominio.ErrNoEncontrado):
			return errIdP("organización por ruc", err)
		}
		id, err := a.idp.CrearOrganizacion(ictx, OrganizacionIdP{Alias: alias, Nombre: emp.RazonSocial, RUC: emp.RUC},
			dominio.PreferenciasPredeterminadas().MfaObligatorioAdmins)
		if err != nil {
			return errIdP("crear organización", err)
		}
		org = OrganizacionIdP{ID: id, Alias: alias, Nombre: emp.RazonSocial, RUC: emp.RUC}
	default:
		return errIdP("organización", err)
	}
	sig := *av
	sig.Paso, sig.Detalle.KcOrgID = dominio.PasoOrgIdP, org.ID
	err = a.enTx(ctx, av.Detalle.TenantID, func(ctx context.Context, tx TxAlta) error {
		if err := tx.FijarOrganizacion(ctx, av.Detalle.TenantID, org.ID); err != nil {
			return err
		}
		return tx.GuardarAvance(ctx, sig)
	})
	if err != nil {
		return err
	}
	*av = sig
	return nil
}

// grupos: paso GRUPOS (los seis roles de empresa, R237).
func (a *Alta) grupos(ctx context.Context, av *AvanceAlta, _ dominio.Empresa) error {
	ictx, cancel := context.WithTimeout(ctx, a.plazoIdP)
	defer cancel()
	if err := a.idp.AsegurarGruposRol(ictx, av.Detalle.TenantID, dominio.RolesEmpresa); err != nil {
		return errIdP("grupos", err)
	}
	return a.avance(ctx, av, dominio.PasoGrupos)
}

// duenoIdP: paso DUENO_IDP. Busca al dueño por email: si no existe lo crea
// (creado_por_op = op del alta, mfa_requerido); si existe y no lo creó esta
// alta, es un usuario previo (R58). Membresía y rol-empresa-owner.
func (a *Alta) duenoIdP(ctx context.Context, av *AvanceAlta, _ dominio.Empresa) error {
	ictx, cancel := context.WithTimeout(ctx, a.plazoIdP)
	defer cancel()
	d, tid, op := av.Detalle.Dueno, av.Detalle.TenantID, av.Detalle.Op
	// mfa: la empresa nace con MFA obligatorio para owner/admin (preferencias por defecto).
	mfa := dominio.PreferenciasPredeterminadas().MfaObligatorioAdmins
	id, err := a.idp.BuscarPorEmail(ictx, d.Email)
	ya := err == nil
	switch {
	case err == nil:
		creadoPor, err := a.idp.OperacionDeUsuario(ictx, id)
		if err != nil {
			return errIdP("usuario", err)
		}
		ya = creadoPor != op
	case errors.Is(err, dominio.ErrNoEncontrado):
		id, err = a.idp.CrearUsuario(ictx, UsuarioIdP{Email: d.Email, Nombres: d.Nombres, Apellidos: d.Apellidos, Op: op, MfaRequerido: mfa})
		if errors.Is(err, ErrEmailEnIdP) { // carrera: otro lo creó entre la búsqueda y el alta
			ya = true
			id, err = a.idp.BuscarPorEmail(ictx, d.Email)
		}
		if err != nil {
			return errIdP("crear usuario", err)
		}
	default:
		return errIdP("buscar usuario", err)
	}
	estado := dominio.EstadoInvitado
	if ya {
		est, err := a.idp.EstadoUsuario(ictx, id)
		if err != nil {
			return errIdP("estado", err)
		}
		if !est.Habilitado {
			if err := a.idp.Habilitar(ictx, id, true); err != nil {
				return errIdP("habilitar", err)
			}
		}
		if !est.Pendiente {
			estado = dominio.EstadoActivo
		}
		if mfa {
			if err := a.idp.FijarMfaRequerido(ictx, id, true); err != nil {
				return errIdP("mfa_requerido", err)
			}
		}
	}
	empresas, err := a.idp.EmpresasDelUsuario(ictx, id)
	if err != nil {
		return errIdP("empresas", err)
	}
	if !slices.Contains(empresas, tid) {
		if err := a.idp.AgregarMiembro(ictx, tid, id); err != nil {
			return errIdP("membresía", err)
		}
	}
	if err := a.idp.CambiarRoles(ictx, tid, id, []string{dominio.RolOwner}, nil); err != nil {
		return errIdP("roles", err)
	}
	av.Detalle.DuenoID, av.Detalle.DuenoYaRegistrado, av.Detalle.DuenoEstado = id, ya, estado
	paso := dominio.PasoDuenoIdP
	if ya {
		paso = dominio.PasoInvitado // un usuario previo no recibe invitación (R58): aviso al final
	}
	return a.avance(ctx, av, paso)
}

// invitar: paso INVITACION (solo dueño nuevo). Si el proceso se corta entre
// el envío y el registro del paso, la reanudación vuelve a enviar el correo
// (el enlace anterior sigue sirviendo hasta que vence).
func (a *Alta) invitar(ctx context.Context, av *AvanceAlta, _ dominio.Empresa) error {
	ictx, cancel := context.WithTimeout(ctx, a.plazoIdP)
	defer cancel()
	if err := a.idp.EnviarInvitacion(ictx, av.Detalle.DuenoID, dominio.PreferenciasPredeterminadas().MfaObligatorioAdmins); err != nil {
		return errIdP("invitación", err)
	}
	return a.avance(ctx, av, dominio.PasoInvitado)
}

// completar: paso COMPLETA. Una tx: usuarios_empresa del dueño, auditoría,
// UsuarioEmpresaRegistrado y altas_empresa COMPLETA.
func (a *Alta) completar(ctx context.Context, av *AvanceAlta, _ dominio.Empresa) error {
	u := dominio.NuevoDueno(av.Detalle.DuenoID, av.Detalle.Dueno, av.Detalle.DuenoEstado)
	sig := *av
	sig.Paso, sig.Estado = dominio.PasoCompleta, dominio.AltaCompletada
	err := a.enTx(ctx, av.Detalle.TenantID, func(ctx context.Context, tx TxAlta) error {
		if err := tx.InsertarUsuario(ctx, u, av.Detalle.Actor); err != nil {
			return err
		}
		if err := tx.Auditar(ctx, Auditoria{Actor: av.Detalle.Actor, Accion: AccionCrear, Entidad: EntidadUsuario,
			EntidadID: u.ID, Despues: VistaUsuario(u)}); err != nil {
			return err
		}
		agregado, err := uuid.Parse(u.ID)
		if err != nil {
			return fmt.Errorf("alta: id del dueño no es UUID (sub del IdP): %w", err)
		}
		if err := tx.Publicar(ctx, Evento{Tipo: TipoUsuarioEmpresaRegistrado, Agregado: agregado, Version: u.Version,
			Data: VistaUsuarioEvento(u)}); err != nil {
			return err
		}
		return tx.GuardarAvance(ctx, sig)
	})
	if err != nil {
		return err
	}
	*av = sig
	return nil
}

// avisar: correo de aviso al dueño que ya existía (R58), mejor esfuerzo.
func (a *Alta) avisar(ctx context.Context, email, empresa string) {
	if a.notificador == nil {
		return
	}
	if err := a.notificador.AvisarAltaEmpresa(ctx, email, empresa); err != nil {
		slog.WarnContext(ctx, "aviso de alta de empresa no enviado", slog.Any("error", err))
	}
}
