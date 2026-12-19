// Package graphqlapi expone el subgrafo de lectura de Organización
// (design §3.3, ADR-008; Federation v2.5 con gqlgen). Lo compone el router
// Cosmo (13-graphql-lectura); el servicio lo sirve en POST /graphql
// (httpapi.RutaGraphQL, sin ruta de Traefik: solo lo llama el router), detrás
// de auth.HTTPMiddleware y
// httpapi.RequiereEmpresa: el router no decide permisos, cada resolver
// verifica el suyo y el tenant sale siempre del token (ORG-R1).
//
// Errores (R165): mensaje enmascarado y extensions.code estable
// (UNAUTHENTICATED, FORBIDDEN, BAD_USER_INPUT, NOT_FOUND, INTERNAL); los de
// validación de la consulta conservan los de gqlgen.
package graphqlapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/graphql/generado"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
	"github.com/sygns13/sisventas-v2-organizacion/internal/permisos"
)

// Códigos de extensions.code.
const (
	CodigoNoAutenticado = "UNAUTHENTICATED"
	CodigoProhibido     = "FORBIDDEN"
	CodigoEntrada       = "BAD_USER_INPUT"
	CodigoNoEncontrado  = "NOT_FOUND"
	CodigoInterno       = "INTERNAL"
)

// Handler del subgrafo sobre las consultas. Va detrás de la autenticación
// (httpapi.Opciones.GraphQL). Solo POST (el router no usa GET); con
// introspección (servicio interno; decisión de T8): los límites de
// profundidad y costo los pone el router.
func Handler(c *aplicacion.Consultas) http.Handler {
	srv := handler.New(generado.NewExecutableSchema(generado.Config{Resolvers: &Resolver{c: c}}))
	srv.AddTransport(transport.POST{})
	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(extension.Introspection{})
	srv.SetErrorPresenter(presentar)
	srv.SetRecoverFunc(func(ctx context.Context, p any) error {
		slog.ErrorContext(ctx, "pánico en un resolver", slog.Any("panico", p))
		return fmt.Errorf("%w: %v", errPanico, p)
	})
	return conCargadores(c.Lecturas(), srv)
}

var errPanico = errors.New("graphql: pánico")

// presentar enmascara los errores de los resolvers (R165). Los de la
// consulta (sintaxis, validación, argumentos) no tienen causa y vienen de
// gqlgen con su código: se dejan.
func presentar(ctx context.Context, err error) *gqlerror.Error {
	g := graphql.DefaultErrorPresenter(ctx, err)
	if g.Err == nil {
		if _, ok := g.Extensions["code"]; ok || g.Message != "" {
			return g
		}
	}
	codigo, mensaje := clasificar(g.Err)
	if codigo == CodigoInterno {
		slog.ErrorContext(ctx, "error en el subgrafo", slog.String("ruta", g.Path.String()), slog.Any("error", g.Err))
	}
	return &gqlerror.Error{
		Message: mensaje, Path: g.Path, Locations: g.Locations,
		Extensions: map[string]any{"code": codigo},
	}
}

func clasificar(err error) (codigo, mensaje string) {
	var val *dominio.ErrValidacion
	switch {
	case errors.Is(err, auth.ErrSinPrincipal):
		return CodigoNoAutenticado, "Falta el token (Authorization: Bearer)."
	case errors.Is(err, auth.ErrSinEmpresa), errors.Is(err, aplicacion.ErrSinTenant):
		return CodigoProhibido, "Esta operación requiere una empresa activa."
	case errors.Is(err, auth.ErrPermiso):
		return CodigoProhibido, "No tiene permiso para esta operación."
	case errors.As(err, &val):
		return CodigoEntrada, mensajeValidacion(val)
	case errors.Is(err, dominio.ErrNoEncontrado):
		return CodigoNoEncontrado, "Recurso no encontrado."
	}
	return CodigoInterno, "Error interno."
}

// mensajeValidacion: "campo: mensaje; …" (el router solo deja pasar code
// en extensions; los campos van en el mensaje).
func mensajeValidacion(v *dominio.ErrValidacion) string {
	campos := make([]string, 0, len(v.Campos))
	for c := range v.Campos {
		campos = append(campos, c)
	}
	sort.Strings(campos)
	partes := make([]string, 0, len(campos))
	for _, c := range campos {
		partes = append(partes, c+": "+strings.Join(v.Campos[c], " "))
	}
	return strings.Join(partes, "; ")
}

// leer: cualquier usuario del tenant (lecturas de configuración y
// catálogos, requirements §5.1).
func leer(ctx context.Context) error { return auth.Autorizar(ctx) }

// gestionar: usuarios:gestionar (usuarios y sus datos personales).
func gestionar(ctx context.Context) error { return auth.Autorizar(ctx, permisos.GestionarUsuarios) }

func principal(ctx context.Context) auth.Principal {
	p, _ := auth.FromContext(ctx)
	return p
}

func valor(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func punteros[T any](v []T) []*T {
	out := make([]*T, 0, len(v))
	for i := range v {
		out = append(out, &v[i])
	}
	return out
}
