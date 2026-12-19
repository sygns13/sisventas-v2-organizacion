package grpcapi

import (
	pb "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/grpc/pb/sv/organizacion/v1"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// aProto convierte el estado al mensaje del contrato (mismo contenido que el
// data de OrganizacionSnapshot: se arma desde las mismas vistas).
func aProto(e aplicacion.EstadoTenant) *pb.EstadoTenant {
	v := aplicacion.VistaEstadoTenant(e)
	out := &pb.EstadoTenant{
		Empresa: &pb.Empresa{
			Id: v.Empresa.ID.String(), Ruc: v.Empresa.RUC, RazonSocial: v.Empresa.RazonSocial,
			NombreComercial: v.Empresa.NombreComercial, DireccionFiscal: v.Empresa.DireccionFiscal,
			Ubigeo: v.Empresa.Ubigeo, Telefono: v.Empresa.Telefono, Email: v.Empresa.Email,
			Estado: estadoEmpresa(v.Empresa.Estado), Version: int32(v.Empresa.Version), //nolint:gosec // G115: versión pequeña
		},
		Modulos: &pb.ModulosEmpresa{
			Habilitados: e.Modulos.Mapa(),
			Version:     int32(v.Modulos.Version), //nolint:gosec // G115: versión pequeña
		},
		Preferencias: &pb.PreferenciasEmpresa{
			ImpresionCopias:      int32(v.Preferencias.ImpresionCopias), //nolint:gosec // G115: 0 a 5
			ImpresionVistaPrevia: v.Preferencias.ImpresionVistaPrevia,
			ImpresionFormato:     formato(v.Preferencias.ImpresionFormato),
			MfaObligatorioAdmins: v.Preferencias.MfaObligatorioAdmins,
			MonedaPredeterminada: v.Preferencias.MonedaPredeterminada,
			Version:              int32(v.Preferencias.Version), //nolint:gosec // G115: versión pequeña
		},
	}
	for _, est := range v.Establecimientos {
		out.Establecimientos = append(out.Establecimientos, &pb.Establecimiento{
			Id: est.ID.String(), Nombre: est.Nombre, Codigo: est.Codigo, CodigoSunat: est.CodigoSunat,
			EsPuntoVenta: est.EsPuntoVenta, EsAlmacen: est.EsAlmacen, Direccion: est.Direccion, Ubigeo: est.Ubigeo,
			HeredaDomicilioFiscal: est.HeredaDomicilioFiscal, Activo: est.Activo,
			Version: int32(est.Version), //nolint:gosec // G115: versión pequeña
		})
	}
	for _, t := range v.Tasas {
		out.Tasas = append(out.Tasas, &pb.TasaImpuesto{
			Id: t.ID.String(), CodigoTributo: t.CodigoTributo, Nombre: t.Nombre, Porcentaje: t.Porcentaje,
			VigenteDesde: t.VigenteDesde, VigenteHasta: t.VigenteHasta, Predeterminada: t.Predeterminada,
			Version: int32(t.Version), //nolint:gosec // G115: versión pequeña
		})
	}
	for _, u := range v.Usuarios {
		ids := make([]string, 0, len(u.EstablecimientoIDs))
		for _, id := range u.EstablecimientoIDs {
			ids = append(ids, id.String())
		}
		out.Usuarios = append(out.Usuarios, &pb.UsuarioResumen{
			Id: u.UsuarioID, Nombres: u.Nombres, Apellidos: u.Apellidos, Roles: u.Roles,
			TodosEstablecimientos: u.TodosEstablecimientos, EstablecimientoIds: ids,
			Estado:  estadoUsuario(u.Estado),
			Version: int32(u.Version), //nolint:gosec // G115: versión pequeña
		})
	}
	return out
}

func estadoEmpresa(s string) pb.EstadoEmpresa {
	switch s {
	case dominio.EmpresaActiva:
		return pb.EstadoEmpresa_ESTADO_EMPRESA_ACTIVA
	case dominio.EmpresaSuspendida:
		return pb.EstadoEmpresa_ESTADO_EMPRESA_SUSPENDIDA
	}
	return pb.EstadoEmpresa_ESTADO_EMPRESA_UNSPECIFIED
}

func formato(s string) pb.FormatoImpresion {
	switch s {
	case "TICKET_80MM":
		return pb.FormatoImpresion_FORMATO_IMPRESION_TICKET_80MM
	case "A4":
		return pb.FormatoImpresion_FORMATO_IMPRESION_A4
	}
	return pb.FormatoImpresion_FORMATO_IMPRESION_UNSPECIFIED
}

func estadoUsuario(s string) pb.EstadoUsuario {
	switch s {
	case dominio.EstadoPendienteIdP:
		return pb.EstadoUsuario_ESTADO_USUARIO_PENDIENTE_IDP
	case dominio.EstadoInvitado:
		return pb.EstadoUsuario_ESTADO_USUARIO_INVITADO
	case dominio.EstadoActivo:
		return pb.EstadoUsuario_ESTADO_USUARIO_ACTIVO
	case dominio.EstadoInactivo:
		return pb.EstadoUsuario_ESTADO_USUARIO_INACTIVO
	case dominio.EstadoFallido:
		return pb.EstadoUsuario_ESTADO_USUARIO_FALLIDO
	}
	return pb.EstadoUsuario_ESTADO_USUARIO_UNSPECIFIED
}
