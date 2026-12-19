package graphqlapi

import "github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"

// Resolver raíz del subgrafo (fuera de organizacion.resolvers.go: gqlgen reescribe ese
// archivo). Cada resolver verifica su permiso (design §7): lecturas de
// configuración y catálogos para cualquier usuario del tenant (leer),
// usuarios y datos personales con usuarios:gestionar (gestionar).
type Resolver struct {
	c *aplicacion.Consultas
}
