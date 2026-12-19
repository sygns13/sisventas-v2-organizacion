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

	// Cuentas de servicio, gRPC interno (design §3.2; decisión de T7).

	// LeerEstado: ObtenerEstadoTenant de un tenant.
	LeerEstado = "organizacion:estado-leer"
	// Snapshots: SolicitarSnapshots de tenants indicados.
	Snapshots = "organizacion:snapshots"
	// SnapshotsTodos: SolicitarSnapshots sin tenants (= todos; solo
	// svc-migracion).
	SnapshotsTodos = "organizacion:snapshots-todos"
)

//go:embed politica.yaml
var fsys embed.FS

// Politica carga la política embebida (pánico si el YAML es inválido: error
// de compilación del servicio, lo detecta la prueba).
func Politica() *auth.Politica { return auth.MustPolitica(fsys, "politica.yaml") }
