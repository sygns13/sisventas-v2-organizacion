package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// ErrIdentidad: el IdP no respondió o rechazó la operación. La transacción
// se deshace (nada queda a medias en la BD) y HTTP responde 503: reintentar
// es seguro porque el recálculo es idempotente (decisión de T5).
var ErrIdentidad = errors.New("aplicacion: proveedor de identidad no disponible")

// RegistrarTasa aplica POST /tasas-impuesto (H-ORG-04).
func (s *Servicio) RegistrarTasa(ctx context.Context, actor string, d dominio.DatosTasa) (dominio.TasaImpuesto, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.TasaImpuesto{}, err
	}
	d = d.Normalizar()
	var res dominio.TasaImpuesto
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		p, errs := d.Validar()
		if err := errs.Err(); err != nil {
			return err
		}
		id, err := s.nuevoID()
		if err != nil {
			return fmt.Errorf("aplicacion: generar id: %w", err)
		}
		nueva := dominio.NuevaTasa(id, d, p)
		if err := guardarTasa(ctx, tx, nueva, "vigenteDesde", func() error { return tx.InsertarTasa(ctx, nueva, actor) }); err != nil {
			return err
		}
		res = nueva
		return publicarTasas(ctx, tx, actor, AccionCrear, emp, nil, nueva)
	})
	return res, err
}

// ModificarTasa aplica PUT /tasas-impuesto/{id}: solo una tasa que aún no
// entra en vigencia (ORG-R4).
func (s *Servicio) ModificarTasa(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosTasa) (dominio.TasaImpuesto, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.TasaImpuesto{}, err
	}
	d = d.Normalizar()
	var res dominio.TasaImpuesto
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		actual, err := tx.TasaParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		p, errs := d.Validar()
		if err := errs.Err(); err != nil {
			return err
		}
		nueva, err := actual.Modificar(d, p, s.hoy())
		if err != nil {
			return err
		}
		if err := guardarTasa(ctx, tx, nueva, "vigenteDesde", func() error { return tx.GuardarTasa(ctx, nueva) }); err != nil {
			return err
		}
		res = nueva
		return publicarTasas(ctx, tx, actor, AccionModificar, emp, &actual, nueva)
	})
	return res, err
}

// CerrarVigenciaTasa aplica POST /tasas-impuesto/{id}/cerrar-vigencia. La
// misma fecha que ya tiene no cambia nada (no sube versiones ni publica).
func (s *Servicio) CerrarVigenciaTasa(ctx context.Context, actor string, id uuid.UUID, version int, hasta time.Time) (dominio.TasaImpuesto, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.TasaImpuesto{}, err
	}
	var res dominio.TasaImpuesto
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		actual, err := tx.TasaParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		nueva, cambio, err := actual.CerrarVigencia(hasta, s.hoy())
		if err != nil || !cambio {
			res = actual
			return err
		}
		if err := guardarTasa(ctx, tx, nueva, "vigenteHasta", func() error { return tx.GuardarTasa(ctx, nueva) }); err != nil {
			return err
		}
		res = nueva
		return publicarTasas(ctx, tx, actor, AccionCerrarVigencia, emp, &actual, nueva)
	})
	return res, err
}

// guardarTasa valida las vigencias contra las demás tasas (primera barrera,
// bajo el bloqueo de la empresa) y guarda; la restricción EXCLUDE de la BD es
// la segunda. campo: el del comando que fija la vigencia en conflicto.
func guardarTasa(ctx context.Context, tx Tx, t dominio.TasaImpuesto, campo string, guardar func() error) error {
	todas, err := tx.Tasas(ctx)
	if err != nil {
		return err
	}
	err = dominio.ValidarVigencias(t, todas)
	if err == nil {
		err = guardar()
	}
	switch {
	case errors.Is(err, dominio.ErrSolapeVigencia):
		return dominio.Validacion(campo, dominio.MsgSolapeVigencia)
	case errors.Is(err, dominio.ErrPredeterminadaDuplicada):
		if campo == "vigenteDesde" {
			campo = "predeterminada"
		}
		return dominio.Validacion(campo, dominio.MsgPredeterminadaDuplicada)
	}
	return err
}

// publicarTasas sube version_tasas, audita la tasa (ORG-R8) y encola
// TasasImpuestoActualizadas con todas las tasas del tenant (estado completo).
func publicarTasas(ctx context.Context, tx Tx, actor, accion string, emp dominio.Empresa, antes *dominio.TasaImpuesto, despues dominio.TasaImpuesto) error {
	version := emp.VersionTasas + 1
	if err := tx.FijarVersionTasas(ctx, emp.ID, version); err != nil {
		return err
	}
	var vAntes any
	if antes != nil {
		vAntes = VistaTasa(*antes)
	}
	if err := tx.Auditar(ctx, Auditoria{
		Actor: actor, Accion: accion, Entidad: EntidadTasaImpuesto, EntidadID: despues.ID.String(),
		Antes: vAntes, Despues: VistaTasa(despues),
	}); err != nil {
		return err
	}
	todas, err := tx.Tasas(ctx)
	if err != nil {
		return err
	}
	return tx.Publicar(ctx, Evento{Tipo: TipoTasasImpuestoActualizadas, Agregado: emp.ID, Version: version, Data: VistaTasas(todas)})
}

// ModificarModulos aplica PUT /modulos (H-ORG-05, ADR-014): estado completo
// con If-Match sobre la versión por tenant (R191). Sin diferencias no sube la
// versión ni publica.
func (s *Servicio) ModificarModulos(ctx context.Context, actor string, version int, e dominio.EstadoModulos) (dominio.Modulos, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Modulos{}, err
	}
	var res dominio.Modulos
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		emp, err := tx.EmpresaParaActualizar(ctx, tid)
		if err != nil {
			return err
		}
		if emp.VersionModulos != version {
			return dominio.ErrVersion
		}
		estado, err := tx.Modulos(ctx)
		if err != nil {
			return err
		}
		actual := dominio.Modulos{EstadoModulos: estado, Version: emp.VersionModulos}
		nuevo, cambio, ajuste := actual.Aplicar(e)
		res = nuevo
		if !cambio {
			return nil
		}
		if err := tx.GuardarModulos(ctx, e, actor); err != nil {
			return err
		}
		if err := tx.FijarVersionModulos(ctx, emp.ID, nuevo.Version); err != nil {
			return err
		}
		if err := tx.Auditar(ctx, Auditoria{
			Actor: actor, Accion: AccionModificar, Entidad: EntidadModulos, EntidadID: emp.ID.String(),
			Antes: VistaModulos(actual), Despues: VistaModulos(nuevo),
		}); err != nil {
			return err
		}
		return tx.Publicar(ctx, Evento{Tipo: TipoModulosEmpresaActualizados, Agregado: emp.ID, Version: nuevo.Version,
			Data: ModulosEventoVista{Modulos: VistaModulos(nuevo), RequiereAjusteInicial: ajuste}})
	})
	return res, err
}

// ModificarPreferencias aplica PUT /preferencias (H-ORG-06). Si cambia
// mfaObligatorioAdmins, recalcula mfa_requerido de los owner/admin de la
// empresa en el IdP dentro de la transacción: si el IdP falla, se deshace todo
// (ErrIdentidad → 503).
func (s *Servicio) ModificarPreferencias(ctx context.Context, actor string, version int, d dominio.DatosPreferencias) (dominio.Preferencias, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Preferencias{}, err
	}
	var res dominio.Preferencias
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		if _, err := tx.EmpresaParaActualizar(ctx, tid); err != nil {
			return err
		}
		actual, err := tx.Preferencias(ctx)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		if err := d.Validar().Err(); err != nil {
			return err
		}
		nuevas, cambio, cambioMfa := actual.Aplicar(d)
		res = nuevas
		if !cambio {
			return nil
		}
		if err := tx.GuardarPreferencias(ctx, nuevas, actor); err != nil {
			return err
		}
		if err := tx.Auditar(ctx, Auditoria{
			Actor: actor, Accion: AccionModificar, Entidad: EntidadPreferencias, EntidadID: tid.String(),
			Antes: VistaPreferencias(actual), Despues: VistaPreferencias(nuevas),
		}); err != nil {
			return err
		}
		if err := tx.Publicar(ctx, Evento{Tipo: TipoConfiguracionActualizada, Agregado: tid, Version: nuevas.Version,
			Data: VistaPreferencias(nuevas)}); err != nil {
			return err
		}
		if cambioMfa {
			return s.sincronizarMfa(ctx, tx, tid, nuevas.MfaObligatorioAdmins)
		}
		return nil
	})
	return res, err
}

// sincronizarMfa recalcula mfa_requerido de cada owner/admin de la empresa
// (true si lo es en alguna empresa con MFA, R54) y el atributo informativo de
// la organización. Corre después de guardar las preferencias, en la misma tx.
func (s *Servicio) sincronizarMfa(ctx context.Context, tx Tx, tid uuid.UUID, obligatorio bool) error {
	usuarios, err := tx.AdministradoresEmpresa(ctx)
	if err != nil {
		return err
	}
	for _, u := range usuarios {
		requerido, err := tx.MfaRequerido(ctx, u)
		if err != nil {
			return err
		}
		if err := s.idp.FijarMfaRequerido(ctx, u, requerido); err != nil {
			return fmt.Errorf("%w: mfa_requerido: %w", ErrIdentidad, err)
		}
	}
	if err := s.idp.FijarMfaOrganizacion(ctx, tid, obligatorio); err != nil {
		return fmt.Errorf("%w: organización: %w", ErrIdentidad, err)
	}
	return nil
}
