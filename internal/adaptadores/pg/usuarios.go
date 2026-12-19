package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// unicidadUsuario: índices únicos de usuarios_empresa (segunda barrera,
// 00004; la primera es UsuarioDuplicado bajo el bloqueo de la empresa). El
// email repetido → 409; el documento → 422; la PK (un usuario del realm ya
// en el tenant, R58) → 409.
func unicidadUsuario(err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != datos.CodigoUnico {
		return err
	}
	switch pe.ConstraintName {
	case "usuarios_empresa_email", "usuarios_empresa_pkey":
		return fmt.Errorf("%w: el usuario ya es de esta empresa", dominio.ErrDuplicado)
	case "usuarios_empresa_documento":
		return dominio.Validacion("numeroDocumento", aplicacion.MsgDocumentoDuplicado)
	}
	return err
}

func (t *txPG) TipoDocumento(ctx context.Context, codigo string) (*dominio.TipoDocumento, error) {
	filas, err := t.q.TipoDocumento(ctx, codigo)
	if err != nil || len(filas) == 0 {
		return nil, err
	}
	f := filas[0]
	return &dominio.TipoDocumento{
		Codigo: f.Codigo, LongitudMin: deInt2(f.LongitudMin), LongitudMax: deInt2(f.LongitudMax), SoloDigitos: f.SoloDigitos,
	}, nil
}

func (t *txPG) EstablecimientosExistentes(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	return t.q.EstablecimientosExistentes(ctx, ids)
}

func (t *txPG) UsuarioDuplicado(ctx context.Context, email string, tipo, numero *string, excluir string) (aplicacion.DuplicadosUsuario, error) {
	f, err := t.q.UsuarioDuplicado(ctx, sqlc.UsuarioDuplicadoParams{
		Email: email, Excluir: excluir, TipoDocumento: aTexto(tipo), NumeroDocumento: aTexto(numero),
	})
	if err != nil {
		return aplicacion.DuplicadosUsuario{}, err
	}
	return aplicacion.DuplicadosUsuario{Email: f.Email, Documento: f.Documento}, nil
}

func (t *txPG) InsertarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return unicidadUsuario(t.q.InsertarUsuario(ctx, sqlc.InsertarUsuarioParams{
		ID: u.ID, TenantID: tid, Email: u.Email, Nombres: u.Nombres, Apellidos: u.Apellidos,
		TipoDocumento: aTexto(u.TipoDocumento), NumeroDocumento: aTexto(u.NumeroDocumento), Telefono: aTexto(u.Telefono),
		Roles: u.Roles, TodosEstablecimientos: u.Establecimientos.Todos, Estado: u.Estado,
		Version: int32(u.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	}))
}

func (t *txPG) ConfirmarUsuario(ctx context.Context, op string, u dominio.UsuarioEmpresa, actor string) error {
	n, err := t.q.ConfirmarUsuario(ctx, sqlc.ConfirmarUsuarioParams{
		ID: u.ID, Estado: u.Estado, Actor: pgtype.Text{String: actor, Valid: true}, Op: op,
	})
	if err := filaActualizada(n, unicidadUsuario(err)); err != nil {
		return err
	}
	return t.asignarEstablecimientos(ctx, u)
}

func (t *txPG) MarcarUsuarioFallido(ctx context.Context, op string) error {
	return t.q.MarcarUsuarioFallido(ctx, op)
}

func (t *txPG) UsuarioParaActualizar(ctx context.Context, id string) (dominio.UsuarioEmpresa, error) {
	f, err := t.q.UsuarioParaActualizar(ctx, id)
	if err != nil {
		return dominio.UsuarioEmpresa{}, noEncontrado(err)
	}
	ids, err := t.q.EstablecimientosDeUsuario(ctx, id)
	if err != nil {
		return dominio.UsuarioEmpresa{}, err
	}
	return dominio.UsuarioEmpresa{
		ID: f.ID, Email: f.Email, Nombres: f.Nombres, Apellidos: f.Apellidos, TipoDocumento: deTexto(f.TipoDocumento),
		NumeroDocumento: deTexto(f.NumeroDocumento), Telefono: deTexto(f.Telefono), Roles: f.Roles,
		Establecimientos: dominio.Asignacion{Todos: f.TodosEstablecimientos, IDs: ids},
		Estado:           f.Estado, Version: int(f.Version),
	}, nil
}

func (t *txPG) GuardarUsuario(ctx context.Context, u dominio.UsuarioEmpresa, actor string) error {
	n, err := t.q.ActualizarUsuario(ctx, sqlc.ActualizarUsuarioParams{
		ID: u.ID, Email: u.Email, Nombres: u.Nombres, Apellidos: u.Apellidos, TipoDocumento: aTexto(u.TipoDocumento),
		NumeroDocumento: aTexto(u.NumeroDocumento), Telefono: aTexto(u.Telefono), Roles: u.Roles,
		TodosEstablecimientos: u.Establecimientos.Todos, Estado: u.Estado,
		Version: int32(u.Version), //nolint:gosec // G115: versión pequeña
		Actor:   pgtype.Text{String: actor, Valid: true},
	})
	if err := filaActualizada(n, unicidadUsuario(err)); err != nil {
		return err
	}
	if err := t.q.BorrarEstablecimientosDeUsuario(ctx, u.ID); err != nil {
		return err
	}
	return t.asignarEstablecimientos(ctx, u)
}

// asignarEstablecimientos: la FK (tenant_id, establecimiento_id) es la
// segunda barrera contra un establecimiento de otro tenant (R53).
func (t *txPG) asignarEstablecimientos(ctx context.Context, u dominio.UsuarioEmpresa) error {
	if len(u.Establecimientos.IDs) == 0 {
		return nil
	}
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return t.q.AsignarEstablecimientos(ctx, sqlc.AsignarEstablecimientosParams{
		TenantID: tid, UsuarioID: u.ID, Ids: u.Establecimientos.IDs,
	})
}

func (t *txPG) OwnersActivos(ctx context.Context) (int, error) {
	n, err := t.q.ContarOwnersActivos(ctx)
	return int(n), err
}

func deInt2(v pgtype.Int2) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int16)
	return &n
}
