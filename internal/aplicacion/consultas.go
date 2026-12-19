package aplicacion

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Lecturas: puerto de solo lectura del subgrafo GraphQL (design §3.3, T8).
// Las del tenant corren en una transacción de solo lectura del tenant del
// contexto (RLS, ADR-005), una por llamada; las de catálogos no tienen
// tenant. Las "PorID"/"PorCodigo" son los lotes de los DataLoader: devuelven
// solo lo que existe (en el tenant), sin orden garantizado.
type Lecturas interface {
	EmpresasPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Empresa, error)
	// Establecimientos: todos, o solo activos/inactivos (activos != nil),
	// ordenados por código SUNAT.
	Establecimientos(ctx context.Context, activos *bool) ([]dominio.Establecimiento, error)
	EstablecimientosPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Establecimiento, error)
	// EstablecimientosDeUsuarios: los asignados a cada usuario (sin entrada
	// para "todos" o sin asignación).
	EstablecimientosDeUsuarios(ctx context.Context, usuarios []string) (map[string][]dominio.Establecimiento, error)
	// MisEstablecimientos: activos asignados al usuario (todos si
	// todos_establecimientos); vacío si no es INVITADO/ACTIVO en el tenant.
	MisEstablecimientos(ctx context.Context, usuario string) ([]dominio.Establecimiento, error)
	Tasas(ctx context.Context) ([]dominio.TasaImpuesto, error)
	// Modulos lleva la versión por tenant (empresas.version_modulos).
	Modulos(ctx context.Context) (dominio.Modulos, error)
	// Preferencias: sin fila, las predeterminadas.
	Preferencias(ctx context.Context) (dominio.Preferencias, error)
	// Usuarios: página (patrón ILIKE ya escapado) y total, en la misma tx.
	Usuarios(ctx context.Context, patron string, limite, desde int) ([]dominio.UsuarioEmpresa, int, error)
	UsuariosPorID(ctx context.Context, ids []string) ([]dominio.UsuarioEmpresa, error)

	Departamentos(ctx context.Context) ([]dominio.Departamento, error)
	Provincias(ctx context.Context, departamento string) ([]dominio.Provincia, error)
	Distritos(ctx context.Context, provincia string) ([]dominio.Distrito, error)
	DistritosPorUbigeo(ctx context.Context, ubigeos []string) ([]dominio.Distrito, error)
	TiposDocumento(ctx context.Context) ([]dominio.TipoDocumento, error)
	TiposDocumentoPorCodigo(ctx context.Context, codigos []string) ([]dominio.TipoDocumento, error)
}

// Límites de usuariosEmpresa (H-ORG-07; decisión de T8).
const (
	TamanoMaximo = 100
	BuscarMaximo = 100
)

// Consultas: casos de uso de lectura del subgrafo. Los permisos los
// verifica cada resolver (design §7); aquí, el tenant y las reglas.
type Consultas struct {
	l     Lecturas
	ahora func() time.Time
}

// NuevasConsultas crea las consultas sobre el puerto.
func NuevasConsultas(l Lecturas) *Consultas { return &Consultas{l: l, ahora: time.Now} }

// ConRelojConsultas fija el reloj (pruebas).
func (c *Consultas) ConRelojConsultas(ahora func() time.Time) *Consultas {
	c.ahora = ahora
	return c
}

// Lecturas expone el puerto para los DataLoader del adaptador.
func (c *Consultas) Lecturas() Lecturas { return c.l }

// EmpresaActual: la empresa del tenant del token (ORG-R1).
func (c *Consultas) EmpresaActual(ctx context.Context) (dominio.Empresa, error) {
	tid, err := tenantDe(ctx)
	if err != nil {
		return dominio.Empresa{}, err
	}
	es, err := c.l.EmpresasPorID(ctx, []uuid.UUID{tid})
	if err != nil {
		return dominio.Empresa{}, err
	}
	if len(es) == 0 {
		return dominio.Empresa{}, dominio.ErrNoEncontrado
	}
	return es[0], nil
}

// Establecimientos del tenant (cualquier usuario del tenant, §5.1).
func (c *Consultas) Establecimientos(ctx context.Context, activos *bool) ([]dominio.Establecimiento, error) {
	return c.l.Establecimientos(ctx, activos)
}

// MisEstablecimientos: los del usuario del token (L5, IDN-R6).
func (c *Consultas) MisEstablecimientos(ctx context.Context, usuario string) ([]dominio.Establecimiento, error) {
	if usuario == "" {
		return []dominio.Establecimiento{}, nil
	}
	return c.l.MisEstablecimientos(ctx, usuario)
}

// HoraServidor: ahora en America/Lima (reemplaza /almacens-date, ADR-012).
func (c *Consultas) HoraServidor() time.Time { return dominio.HoraLima(c.ahora()) }

// TasasImpuesto: todas, o las vigentes en una fecha (AAAA-MM-DD).
func (c *Consultas) TasasImpuesto(ctx context.Context, vigentesEn *string) ([]dominio.TasaImpuesto, error) {
	var d time.Time
	if vigentesEn != nil {
		var err error
		if d, err = dominio.ParseFecha(*vigentesEn); err != nil {
			return nil, dominio.Validacion("vigentesEn", "Fecha inválida (AAAA-MM-DD).")
		}
	}
	ts, err := c.l.Tasas(ctx)
	if err != nil || vigentesEn == nil {
		return ts, err
	}
	out := make([]dominio.TasaImpuesto, 0, len(ts))
	for _, t := range ts {
		if t.VigenteEn(d) {
			out = append(out, t)
		}
	}
	return out, nil
}

// Modulos del tenant (con versión).
func (c *Consultas) Modulos(ctx context.Context) (dominio.Modulos, error) { return c.l.Modulos(ctx) }

// Preferencias del tenant.
func (c *Consultas) Preferencias(ctx context.Context) (dominio.Preferencias, error) {
	return c.l.Preferencias(ctx)
}

// PaginaUsuarios: UsuarioEmpresaPagina del contrato.
type PaginaUsuarios struct {
	Items          []dominio.UsuarioEmpresa
	Total          int
	Pagina, Tamano int
}

// UsuariosEmpresa: página de usuarios del tenant con búsqueda por nombre,
// email o número de documento (H-ORG-07, L11), en todos los estados
// (decisión de T8). pagina ≥ 0; tamano entre 1 y TamanoMaximo.
func (c *Consultas) UsuariosEmpresa(ctx context.Context, buscar *string, pagina, tamano int) (PaginaUsuarios, error) {
	errs := dominio.Errores{}
	if pagina < 0 {
		errs.Agregar("pagina", "Debe ser 0 o mayor.")
	}
	if tamano < 1 || tamano > TamanoMaximo {
		errs.Agregar("tamano", "Debe estar entre 1 y 100.")
	}
	texto := ""
	if buscar != nil {
		texto = strings.TrimSpace(*buscar)
	}
	if utf8.RuneCountInString(texto) > BuscarMaximo {
		errs.Agregar("buscar", "Máximo 100 caracteres.")
	}
	if err := errs.Err(); err != nil {
		return PaginaUsuarios{}, err
	}
	items, total, err := c.l.Usuarios(ctx, PatronILIKE(texto), tamano, pagina*tamano)
	if err != nil {
		return PaginaUsuarios{}, err
	}
	return PaginaUsuarios{Items: items, Total: total, Pagina: pagina, Tamano: tamano}, nil
}

// PatronILIKE: "%texto%" con %, _ y \ escapados ("%" si está vacío).
func PatronILIKE(texto string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(texto) + "%"
}

// UsuarioEmpresa: uno del tenant, o nil si no existe en él.
func (c *Consultas) UsuarioEmpresa(ctx context.Context, id string) (*dominio.UsuarioEmpresa, error) {
	us, err := c.l.UsuariosPorID(ctx, []string{id})
	if err != nil || len(us) == 0 {
		return nil, err
	}
	return &us[0], nil
}

// RolesAsignables por un actor con esos roles (IDN-R4).
func (c *Consultas) RolesAsignables(actor []string) []dominio.Rol {
	return dominio.RolesConTexto(actor)
}

// Departamentos del ubigeo INEI.
func (c *Consultas) Departamentos(ctx context.Context) ([]dominio.Departamento, error) {
	return c.l.Departamentos(ctx)
}

// Provincias de un departamento.
func (c *Consultas) Provincias(ctx context.Context, departamento string) ([]dominio.Provincia, error) {
	return c.l.Provincias(ctx, departamento)
}

// Distritos de una provincia.
func (c *Consultas) Distritos(ctx context.Context, provincia string) ([]dominio.Distrito, error) {
	return c.l.Distritos(ctx, provincia)
}

// TiposDocumentoIdentidad activos (SUNAT 06).
func (c *Consultas) TiposDocumentoIdentidad(ctx context.Context) ([]dominio.TipoDocumento, error) {
	return c.l.TiposDocumento(ctx)
}
