// Package permisos: permisos del servicio y su política rol → permisos
// (politica.yaml, embebida; ADR-019).
package permisos

import (
	"embed"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
)

// Permisos (03 requirements §5.1).
const (
	// Configurar: modificar empresa, establecimientos, tasas, módulos y preferencias.
	Configurar = "organizacion:configurar"
	// GestionarUsuarios: crear, modificar, activar, desactivar, reenviar la
	// invitación y restablecer el MFA de los usuarios de la empresa
	// (empresa-admin no asigna empresa-owner: IDN-R4, en el caso de uso).
	GestionarUsuarios = "usuarios:gestionar"
)

//go:embed politica.yaml
var fsys embed.FS

// Politica carga la política embebida (pánico si el YAML es inválido: error
// de compilación del servicio, lo detecta la prueba).
func Politica() *auth.Politica { return auth.MustPolitica(fsys, "politica.yaml") }
