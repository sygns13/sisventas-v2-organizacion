package pg

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/datos"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Lector implementa aplicacion.Lecturas (subgrafo GraphQL, T8) sobre el
// pool de organizacion_app: las lecturas del tenant en datos.InTenantTx
// (RLS), las de catálogos directo sobre el pool (sin RLS; la app solo lee).
type Lector struct {
	pool *pgxpool.Pool
}

// NuevoLector crea el lector.
func NuevoLector(pool *pgxpool.Pool) *Lector { return &Lector{pool: pool} }

var _ aplicacion.Lecturas = (*Lector)(nil)

func (l *Lector) enTenant(ctx context.Context, fn func(q *sqlc.Queries) error) error {
	return datos.InTenantTx(ctx, l.pool, func(tx pgx.Tx) error { return fn(sqlc.New(tx)) })
}

// leer ejecuta una consulta del tenant y devuelve su resultado.
func leer[T any](ctx context.Context, l *Lector, fn func(q *sqlc.Queries) (T, error)) (T, error) {
	var res T
	err := l.enTenant(ctx, func(q *sqlc.Queries) error {
		var err error
		res, err = fn(q)
		return err
	})
	return res, err
}

func (l *Lector) EmpresasPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Empresa, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.EmpresasPorIDsRow, error) { return q.EmpresasPorIDs(ctx, ids) })
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Empresa, 0, len(filas))
	for _, f := range filas {
		out = append(out, dominio.Empresa{
			ID: f.ID, RUC: f.Ruc, RazonSocial: f.RazonSocial, NombreComercial: deTexto(f.NombreComercial),
			DireccionFiscal: f.DireccionFiscal, Ubigeo: f.Ubigeo, Telefono: deTexto(f.Telefono),
			Email: deTexto(f.Email), Version: int(f.Version), VersionModulos: int(f.VersionModulos),
		})
	}
	return out, nil
}

func establecimientos[F ~struct {
	ID                    uuid.UUID
	Nombre                string
	Codigo                string
	CodigoSunat           string
	EsPuntoVenta          bool
	EsAlmacen             bool
	Direccion             string
	Ubigeo                string
	HeredaDomicilioFiscal bool
	Activo                bool
	Version               int32
}](filas []F) []dominio.Establecimiento {
	out := make([]dominio.Establecimiento, 0, len(filas))
	for _, f := range filas {
		out = append(out, establecimiento(sqlc.EstablecimientoDomicilioFiscalRow(f)))
	}
	return out
}

func (l *Lector) Establecimientos(ctx context.Context, activos *bool) ([]dominio.Establecimiento, error) {
	filtro := pgtype.Bool{}
	if activos != nil {
		filtro = pgtype.Bool{Bool: *activos, Valid: true}
	}
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.EstablecimientosFiltradosRow, error) {
		return q.EstablecimientosFiltrados(ctx, filtro)
	})
	return establecimientos(filas), err
}

func (l *Lector) EstablecimientosPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Establecimiento, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.EstablecimientosPorIDsRow, error) {
		return q.EstablecimientosPorIDs(ctx, ids)
	})
	return establecimientos(filas), err
}

func (l *Lector) EstablecimientosDeUsuarios(ctx context.Context, usuarios []string) (map[string][]dominio.Establecimiento, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.EstablecimientosDeUsuariosRow, error) {
		return q.EstablecimientosDeUsuarios(ctx, usuarios)
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string][]dominio.Establecimiento)
	for _, f := range filas {
		out[f.UsuarioID] = append(out[f.UsuarioID], establecimiento(sqlc.EstablecimientoDomicilioFiscalRow{
			ID: f.ID, Nombre: f.Nombre, Codigo: f.Codigo, CodigoSunat: f.CodigoSunat, EsPuntoVenta: f.EsPuntoVenta,
			EsAlmacen: f.EsAlmacen, Direccion: f.Direccion, Ubigeo: f.Ubigeo,
			HeredaDomicilioFiscal: f.HeredaDomicilioFiscal, Activo: f.Activo, Version: f.Version,
		}))
	}
	return out, nil
}

func (l *Lector) MisEstablecimientos(ctx context.Context, usuario string) ([]dominio.Establecimiento, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.MisEstablecimientosRow, error) {
		return q.MisEstablecimientos(ctx, usuario)
	})
	return establecimientos(filas), err
}

func (l *Lector) Tasas(ctx context.Context) ([]dominio.TasaImpuesto, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.TasasRow, error) { return q.Tasas(ctx) })
	if err != nil {
		return nil, err
	}
	out := make([]dominio.TasaImpuesto, 0, len(filas))
	for _, f := range filas {
		t, err := tasaDeFila(f)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (l *Lector) Modulos(ctx context.Context) (dominio.Modulos, error) {
	var res dominio.Modulos
	err := l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.ModulosLectura(ctx)
		if err != nil {
			return err
		}
		m := make(map[string]bool, len(filas))
		for _, f := range filas {
			m[f.Modulo] = f.Habilitado
		}
		res.EstadoModulos = dominio.EstadoDeMapa(m)
		v, err := q.VersionModulos(ctx)
		res.Version = int(v)
		return noEncontrado(err)
	})
	return res, err
}

func (l *Lector) Preferencias(ctx context.Context) (dominio.Preferencias, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.PreferenciasLecturaRow, error) {
		return q.PreferenciasLectura(ctx)
	})
	if err != nil || len(filas) == 0 {
		return dominio.PreferenciasPredeterminadas(), err
	}
	f := filas[0]
	return dominio.Preferencias{DatosPreferencias: dominio.DatosPreferencias{
		ImpresionCopias: int(f.ImpresionCopias), ImpresionVistaPrevia: f.ImpresionVistaPrevia,
		ImpresionFormato: f.ImpresionFormato, MfaObligatorioAdmins: f.MfaObligatorioAdmins,
		MonedaPredeterminada: f.MonedaPredeterminada,
	}, Version: int(f.Version)}, nil
}

func usuario(f sqlc.UsuariosPaginaRow) dominio.UsuarioEmpresa {
	return dominio.UsuarioEmpresa{
		ID: f.ID, Email: f.Email, Nombres: f.Nombres, Apellidos: f.Apellidos, TipoDocumento: deTexto(f.TipoDocumento),
		NumeroDocumento: deTexto(f.NumeroDocumento), Telefono: deTexto(f.Telefono), Roles: dominio.OrdenarRoles(f.Roles),
		Establecimientos: dominio.Asignacion{Todos: f.TodosEstablecimientos},
		Estado:           f.Estado, Version: int(f.Version),
	}
}

func (l *Lector) Usuarios(ctx context.Context, patron string, limite, desde int) ([]dominio.UsuarioEmpresa, int, error) {
	var out []dominio.UsuarioEmpresa
	var total int32
	err := l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.UsuariosPagina(ctx, sqlc.UsuariosPaginaParams{
			Buscar: patron,
			Limite: int32(limite), //nolint:gosec // G115: 1 a 100 (validado)
			Desde:  int32(desde),  //nolint:gosec // G115: página validada
		})
		if err != nil {
			return err
		}
		out = make([]dominio.UsuarioEmpresa, 0, len(filas))
		for _, f := range filas {
			out = append(out, usuario(f))
		}
		total, err = q.ContarUsuarios(ctx, patron)
		return err
	})
	return out, int(total), err
}

func (l *Lector) UsuariosPorID(ctx context.Context, ids []string) ([]dominio.UsuarioEmpresa, error) {
	filas, err := leer(ctx, l, func(q *sqlc.Queries) ([]sqlc.UsuariosPorIDsRow, error) { return q.UsuariosPorIDs(ctx, ids) })
	if err != nil {
		return nil, err
	}
	out := make([]dominio.UsuarioEmpresa, 0, len(filas))
	for _, f := range filas {
		out = append(out, usuario(sqlc.UsuariosPaginaRow(f)))
	}
	return out, nil
}

// ---------------------------------------------------------------- catálogos (sin tenant)

func (l *Lector) Departamentos(ctx context.Context) ([]dominio.Departamento, error) {
	filas, err := sqlc.New(l.pool).ListarDepartamentos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Departamento, 0, len(filas))
	for _, f := range filas {
		out = append(out, dominio.Departamento{Codigo: f.Codigo, Nombre: f.Nombre})
	}
	return out, nil
}

func (l *Lector) Provincias(ctx context.Context, departamento string) ([]dominio.Provincia, error) {
	filas, err := sqlc.New(l.pool).ProvinciasDeDepartamento(ctx, departamento)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Provincia, 0, len(filas))
	for _, f := range filas {
		out = append(out, dominio.Provincia{
			Codigo: f.Codigo, Nombre: f.Nombre,
			Departamento: dominio.Departamento{Codigo: f.Departamento, Nombre: f.DepartamentoNombre},
		})
	}
	return out, nil
}

func distrito(f sqlc.DistritosPorUbigeosRow) dominio.Distrito {
	return dominio.Distrito{Ubigeo: f.Ubigeo, Nombre: f.Nombre, Provincia: dominio.Provincia{
		Codigo: f.Provincia, Nombre: f.ProvinciaNombre,
		Departamento: dominio.Departamento{Codigo: f.Departamento, Nombre: f.DepartamentoNombre},
	}}
}

func (l *Lector) Distritos(ctx context.Context, provincia string) ([]dominio.Distrito, error) {
	filas, err := sqlc.New(l.pool).DistritosDeProvincia(ctx, provincia)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Distrito, 0, len(filas))
	for _, f := range filas {
		out = append(out, distrito(sqlc.DistritosPorUbigeosRow(f)))
	}
	return out, nil
}

func (l *Lector) DistritosPorUbigeo(ctx context.Context, ubigeos []string) ([]dominio.Distrito, error) {
	filas, err := sqlc.New(l.pool).DistritosPorUbigeos(ctx, ubigeos)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.Distrito, 0, len(filas))
	for _, f := range filas {
		out = append(out, distrito(f))
	}
	return out, nil
}

func tipoDocumento(f sqlc.TiposDocumentoPorCodigosRow) dominio.TipoDocumento {
	return dominio.TipoDocumento{
		Codigo: f.Codigo, Abreviatura: f.Abreviatura, Descripcion: f.Descripcion,
		LongitudMin: deInt2(f.LongitudMin), LongitudMax: deInt2(f.LongitudMax), SoloDigitos: f.SoloDigitos,
	}
}

func (l *Lector) TiposDocumento(ctx context.Context) ([]dominio.TipoDocumento, error) {
	filas, err := sqlc.New(l.pool).ListarTiposDocumentoIdentidad(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.TipoDocumento, 0, len(filas))
	for _, f := range filas {
		out = append(out, tipoDocumento(sqlc.TiposDocumentoPorCodigosRow(f)))
	}
	return out, nil
}

func (l *Lector) TiposDocumentoPorCodigo(ctx context.Context, codigos []string) ([]dominio.TipoDocumento, error) {
	filas, err := sqlc.New(l.pool).TiposDocumentoPorCodigos(ctx, codigos)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.TipoDocumento, 0, len(filas))
	for _, f := range filas {
		out = append(out, tipoDocumento(f))
	}
	return out, nil
}
