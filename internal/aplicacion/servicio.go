package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// ErrSinTenant: el contexto no trae el tenant del token (error de wiring:
// el adaptador va después de la autenticación).
var ErrSinTenant = errors.New("aplicacion: contexto sin tenant")

// Servicio implementa los casos de uso de Organización (H-ORG-01, H-ORG-03
// a H-ORG-08). El tenant sale siempre del contexto (token, ORG-R1); actor es
// el sub del token (auditoría).
type Servicio struct {
	repo        Repositorio
	idp         IdentidadPort
	notificador Notificador
	nuevoID     func() (uuid.UUID, error)
	ahora       func() time.Time
	plazoIdP    time.Duration
}

// PlazoIdP: deadline de los comandos que llaman al IdP (ORG-NF2).
const PlazoIdP = 5 * time.Second

// Opcion configura el servicio.
type Opcion func(*Servicio)

// ConReloj fija el reloj (pruebas): "hoy" es su fecha en America/Lima.
func ConReloj(ahora func() time.Time) Opcion { return func(s *Servicio) { s.ahora = ahora } }

// ConNotificador fija el envío del correo de aviso (R58); sin él no se envía.
func ConNotificador(n Notificador) Opcion { return func(s *Servicio) { s.notificador = n } }

// ConPlazoIdP cambia el deadline de los comandos que llaman al IdP.
func ConPlazoIdP(d time.Duration) Opcion { return func(s *Servicio) { s.plazoIdP = d } }

// NuevoServicio crea el servicio.
func NuevoServicio(repo Repositorio, idp IdentidadPort, opts ...Opcion) *Servicio {
	s := &Servicio{repo: repo, idp: idp, nuevoID: uuid.NewV7, ahora: time.Now, plazoIdP: PlazoIdP}
	for _, o := range opts {
		o(s)
	}
	return s
}

// hoy: fecha de negocio en America/Lima (ADR-012).
func (s *Servicio) hoy() time.Time { return dominio.HoyLima(s.ahora()) }

func tenantDe(ctx context.Context) (uuid.UUID, error) {
	id, ok := tenant.From(ctx)
	if !ok {
		return uuid.Nil, ErrSinTenant
	}
	return id, nil
}

// ModificarEmpresa aplica PUT /empresa (H-ORG-01): valida, guarda, audita y
// publica EmpresaActualizada. Si cambia el domicilio fiscal, sincroniza el
// establecimiento 0000 que lo hereda (ORG-R6).
func (s *Servicio) ModificarEmpresa(ctx context.Context, actor string, version int, c dominio.CambioEmpresa) (dominio.Empresa, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Empresa{}, err
	}
	c = c.Normalizar()
	var res dominio.Empresa
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		if emp.Version != version {
			return dominio.ErrVersion
		}
		errs := c.Validar()
		if err := validarUbigeo(ctx, tx, errs, "ubigeo", c.Ubigeo); err != nil {
			return err
		}
		if err := errs.Err(); err != nil {
			return err
		}
		nueva, cambioDomicilio := emp.Aplicar(c)
		if err := tx.GuardarEmpresa(ctx, nueva, actor); err != nil {
			return err
		}
		if err := registrar(ctx, tx, actor, AccionModificar, EntidadEmpresa, nueva.ID,
			VistaEmpresa(emp), VistaEmpresa(nueva), TipoEmpresaActualizada, nueva.Version); err != nil {
			return err
		}
		if cambioDomicilio {
			if err := sincronizarDomicilio(ctx, tx, actor, nueva); err != nil {
				return err
			}
		}
		res = nueva
		return nil
	})
	return res, err
}

func sincronizarDomicilio(ctx context.Context, tx Tx, actor string, emp dominio.Empresa) error {
	df, err := tx.DomicilioFiscal(ctx)
	if err != nil || df == nil {
		return err
	}
	nuevo, cambio := df.SincronizarDomicilio(emp)
	if !cambio {
		return nil
	}
	if err := tx.GuardarEstablecimiento(ctx, nuevo, actor); err != nil {
		return err
	}
	return registrarEstablecimiento(ctx, tx, actor, AccionSincronizarDomicilio, df, nuevo)
}

// CrearEstablecimiento aplica POST /establecimientos (H-ORG-03).
func (s *Servicio) CrearEstablecimiento(ctx context.Context, actor string, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Establecimiento{}, err
	}
	d = d.Normalizar()
	var res dominio.Establecimiento
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		if err := validarEstablecimiento(ctx, tx, d, "", uuid.Nil); err != nil {
			return err
		}
		id, err := s.nuevoID()
		if err != nil {
			return fmt.Errorf("aplicacion: generar id: %w", err)
		}
		nuevo := dominio.NuevoEstablecimiento(id, d, emp)
		if err := tx.InsertarEstablecimiento(ctx, nuevo, actor); err != nil {
			return err
		}
		if err := registrarEstablecimiento(ctx, tx, actor, AccionCrear, nil, nuevo); err != nil {
			return err
		}
		res = nuevo
		return nil
	})
	return res, err
}

// ModificarEstablecimiento aplica PUT /establecimientos/{id} (H-ORG-03).
// Quitar la función de punto de venta al último activo → 422 (ORG-R5).
func (s *Servicio) ModificarEstablecimiento(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosEstablecimiento) (dominio.Establecimiento, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Establecimiento{}, err
	}
	d = d.Normalizar()
	var res dominio.Establecimiento
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		actual, err := tx.EstablecimientoParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		if err := validarEstablecimiento(ctx, tx, d, actual.CodigoSunat, id); err != nil {
			return err
		}
		nuevo := actual.Modificar(d, emp)
		if err := validarPuntoVenta(ctx, tx, actual, nuevo, "esPuntoVenta"); err != nil {
			return err
		}
		if err := tx.GuardarEstablecimiento(ctx, nuevo, actor); err != nil {
			return err
		}
		if err := registrarEstablecimiento(ctx, tx, actor, AccionModificar, &actual, nuevo); err != nil {
			return err
		}
		res = nuevo
		return nil
	})
	return res, err
}

// CambiarEstadoEstablecimiento aplica POST …/activar y …/desactivar. Es
// idempotente: sin cambio no sube la versión ni publica. Desactivar el
// último punto de venta activo → 422 (ORG-R5); no consulta Inventario ni
// Caja (R173, R175).
func (s *Servicio) CambiarEstadoEstablecimiento(ctx context.Context, actor string, id uuid.UUID, activo bool) error {
	tid, err := tenantDe(ctx)
	if err != nil {
		return err
	}
	return s.repo.EnTx(ctx, func(tx Tx) error {
		if _, err := tx.EmpresaParaActualizar(ctx, tid); err != nil {
			return err
		}
		actual, err := tx.EstablecimientoParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nuevo, cambio := actual.ConActivo(activo)
		if !cambio {
			return nil
		}
		if err := validarPuntoVenta(ctx, tx, actual, nuevo, "activo"); err != nil {
			return err
		}
		if err := tx.GuardarEstablecimiento(ctx, nuevo, actor); err != nil {
			return err
		}
		accion := AccionDesactivar
		if activo {
			accion = AccionActivar
		}
		return registrarEstablecimiento(ctx, tx, actor, accion, &actual, nuevo)
	})
}

// validarEstablecimiento: formato, ubigeo en el catálogo y unicidad (L3).
func validarEstablecimiento(ctx context.Context, tx Tx, d dominio.DatosEstablecimiento, codigoActual string, excluir uuid.UUID) error {
	errs := d.Validar(codigoActual)
	if !d.HeredaDomicilioFiscal {
		if err := validarUbigeo(ctx, tx, errs, "ubigeo", d.Ubigeo); err != nil {
			return err
		}
	}
	dup, err := tx.Duplicados(ctx, d, excluir)
	if err != nil {
		return err
	}
	// Solo en los campos sin error de formato (un mensaje útil por campo).
	if dup.Nombre && errs["nombre"] == nil {
		errs.Agregar("nombre", MsgNombreDuplicado)
	}
	if dup.Codigo && errs["codigo"] == nil {
		errs.Agregar("codigo", MsgCodigoDuplicado)
	}
	if dup.CodigoSunat && errs["codigoSunat"] == nil {
		errs.Agregar("codigoSunat", MsgCodigoSunatDuplicado)
	}
	return errs.Err()
}

// validarUbigeo agrega un error si el ubigeo (con formato válido) no existe
// en el catálogo INEI.
func validarUbigeo(ctx context.Context, tx Tx, errs dominio.Errores, campo, ubigeo string) error {
	if errs[campo] != nil {
		return nil
	}
	ok, err := tx.ExisteUbigeo(ctx, ubigeo)
	if err != nil {
		return err
	}
	if !ok {
		errs.Agregar(campo, "No existe en el catálogo de ubigeo.")
	}
	return nil
}

func validarPuntoVenta(ctx context.Context, tx Tx, antes, despues dominio.Establecimiento, campo string) error {
	if !antes.PuntoVentaActivo() || despues.PuntoVentaActivo() {
		return nil
	}
	n, err := tx.PuntosVentaActivos(ctx)
	if err != nil {
		return err
	}
	return dominio.ValidarUltimoPuntoVenta(antes, despues, n, campo)
}

func registrarEstablecimiento(ctx context.Context, tx Tx, actor, accion string, antes *dominio.Establecimiento, despues dominio.Establecimiento) error {
	var vAntes any
	if antes != nil {
		vAntes = VistaEstablecimiento(*antes)
	}
	return registrar(ctx, tx, actor, accion, EntidadEstablecimiento, despues.ID,
		vAntes, VistaEstablecimiento(despues), TipoEstablecimientoActualizado, despues.Version)
}

// registrar audita el cambio (ORG-R8) y encola el evento con el estado
// completo (design §5), en la misma transacción.
func registrar(ctx context.Context, tx Tx, actor, accion, entidad string, id uuid.UUID, antes, despues any, tipo string, version int) error {
	if err := tx.Auditar(ctx, Auditoria{
		Actor: actor, Accion: accion, Entidad: entidad, EntidadID: id.String(), Antes: antes, Despues: despues,
	}); err != nil {
		return err
	}
	return tx.Publicar(ctx, Evento{Tipo: tipo, Agregado: id, Version: version, Data: despues})
}
