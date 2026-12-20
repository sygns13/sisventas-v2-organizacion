package keycloak

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

// Alta de empresa (orgctl, 03 T9; design §6.1): los mismos pasos en el IdP
// que identidad/operacion/empresa-agregar.js, con svc-organizacion (FGAP:
// Organizations completo, map-role sobre los roles de sisventas-api y view
// sobre el cliente sisventas-api, R237).

var _ aplicacion.IdentidadAlta = (*Cliente)(nil)

const (
	attrRUC     = "ruc"
	clienteAPI  = "sisventas-api"
	maxOrgsPorQ = 10
)

type orgRep struct {
	ID         string              `json:"id"`
	Alias      string              `json:"alias"`
	Name       string              `json:"name"`
	Attributes map[string][]string `json:"attributes"`
}

func (o orgRep) dominio() aplicacion.OrganizacionIdP {
	r := aplicacion.OrganizacionIdP{ID: o.ID, Alias: o.Alias, Nombre: o.Name}
	if v := o.Attributes[attrRUC]; len(v) > 0 {
		r.RUC = v[0]
	}
	return r
}

// OrganizacionPorRUC: búsqueda por atributo (q=ruc:<ruc>), filtrada exacta.
func (c *Cliente) OrganizacionPorRUC(ctx context.Context, ruc string) (aplicacion.OrganizacionIdP, error) {
	var orgs []orgRep
	if _, err := c.hacer(ctx, peticion{op: "organización por ruc", metodo: http.MethodGet, idempotente: true, salida: &orgs,
		ruta: "/organizations?briefRepresentation=false&max=" + strconv.Itoa(maxOrgsPorQ) + "&q=" + url.QueryEscape(attrRUC+":"+ruc)}); err != nil {
		return aplicacion.OrganizacionIdP{}, err
	}
	var hall []aplicacion.OrganizacionIdP
	for _, o := range orgs {
		if d := o.dominio(); d.RUC == ruc {
			hall = append(hall, d)
		}
	}
	switch len(hall) {
	case 0:
		return aplicacion.OrganizacionIdP{}, fmt.Errorf("keycloak: organización con ruc: %w", dominio.ErrNoEncontrado)
	case 1:
		return hall[0], nil
	default:
		return aplicacion.OrganizacionIdP{}, fmt.Errorf("%w: %d organizaciones con el ruc %s (revisar en la consola)",
			aplicacion.ErrOrganizacionAjena, len(hall), ruc)
	}
}

// OrganizacionPorAlias: id por alias (lista paginada, como el resto del
// adaptador) y luego la representación completa (atributos).
func (c *Cliente) OrganizacionPorAlias(ctx context.Context, alias string) (aplicacion.OrganizacionIdP, error) {
	tid, err := uuid.Parse(alias)
	if err != nil {
		return aplicacion.OrganizacionIdP{}, fmt.Errorf("keycloak: alias %q: %w", alias, dominio.ErrNoEncontrado)
	}
	var o orgRep
	err = c.enOrganizacion(ctx, tid, func(org string) error {
		_, err := c.hacer(ctx, peticion{op: "leer organización", metodo: http.MethodGet, idempotente: true,
			ruta: "/organizations/" + esc(org), salida: &o})
		return err
	})
	if err != nil {
		return aplicacion.OrganizacionIdP{}, err
	}
	return o.dominio(), nil
}

// CrearOrganizacion: POST /organizations (no se reintenta). Si la respuesta
// se pierde o da 409, busca por alias: si existe con el mismo ruc, es la que
// se acaba de crear.
func (c *Cliente) CrearOrganizacion(ctx context.Context, o aplicacion.OrganizacionIdP, mfaAdmins bool) (string, error) {
	rep := map[string]any{
		"alias": o.Alias, "name": o.Nombre, "enabled": true,
		"attributes": map[string][]string{attrRUC: {o.RUC}, attrMfaOrg: {strconv.FormatBool(mfaAdmins)}},
	}
	cab, err := c.hacer(ctx, peticion{op: "crear organización", metodo: http.MethodPost, ruta: "/organizations", cuerpo: rep})
	if err != nil {
		if estadoHTTP(err) != http.StatusConflict && !reintentable(err) {
			return "", err
		}
		if ex, e := c.OrganizacionPorAlias(ctx, o.Alias); e == nil && ex.RUC == o.RUC {
			return ex.ID, nil
		}
		if estadoHTTP(err) == http.StatusConflict {
			return "", fmt.Errorf("%w: alias o nombre %q ya usado por otra organización", aplicacion.ErrOrganizacionAjena, o.Nombre)
		}
		return "", err
	}
	id := path.Base(cab.Get("Location"))
	if id == "" || id == "." || id == "/" {
		return "", fmt.Errorf("keycloak crear organización: Location inesperada %q", cab.Get("Location"))
	}
	c.orgs.mu.Lock()
	c.orgs.ids[o.Alias] = id
	c.orgs.mu.Unlock()
	return id, nil
}

// idClienteAPI: UUID del cliente sisventas-api (query-clients + view, R237).
func (c *Cliente) idClienteAPI(ctx context.Context) (string, error) {
	c.apiMu.Lock()
	defer c.apiMu.Unlock()
	if c.apiID != "" {
		return c.apiID, nil
	}
	var cs []struct {
		ID       string `json:"id"`
		ClientID string `json:"clientId"`
	}
	if _, err := c.hacer(ctx, peticion{op: "cliente api", metodo: http.MethodGet, idempotente: true, salida: &cs,
		ruta: "/clients?clientId=" + url.QueryEscape(clienteAPI)}); err != nil {
		return "", err
	}
	for _, x := range cs {
		if x.ClientID == clienteAPI {
			c.apiID = x.ID
			return x.ID, nil
		}
	}
	return "", fmt.Errorf("keycloak: cliente %s: %w", clienteAPI, dominio.ErrNoEncontrado)
}

// AsegurarGruposRol: por cada rol, el grupo rol-<rol> de la organización
// (lo crea si falta) con el rol de sisventas-api (POST de role-mappings es
// idempotente: un grupo creado en un intento cortado recibe su rol al
// reanudar).
func (c *Cliente) AsegurarGruposRol(ctx context.Context, tenantID uuid.UUID, roles []string) error {
	api, err := c.idClienteAPI(ctx)
	if err != nil {
		return err
	}
	return c.enOrganizacion(ctx, tenantID, func(org string) error {
		gs, err := c.grupos(ctx, org)
		if err != nil {
			return err
		}
		base := "/organizations/" + esc(org) + "/groups"
		for _, rol := range roles {
			g, ok := gs[rol]
			if !ok {
				cab, err := c.hacer(ctx, peticion{op: "crear grupo", metodo: http.MethodPost, ruta: base,
					cuerpo: map[string]string{"name": prefijoGrupo + rol}, ok: []int{http.StatusConflict}})
				if err != nil {
					return err
				}
				if g = path.Base(cab.Get("Location")); cab.Get("Location") == "" {
					// 409: otro intento lo creó; se vuelve a leer.
					if gs, err = c.grupos(ctx, org); err != nil {
						return err
					}
					if g, ok = gs[rol]; !ok {
						return fmt.Errorf("keycloak: grupo %s%s: %w", prefijoGrupo, rol, dominio.ErrNoEncontrado)
					}
				}
			}
			var rep map[string]any
			if _, err := c.hacer(ctx, peticion{op: "rol de cliente", metodo: http.MethodGet, idempotente: true, salida: &rep,
				ruta: "/clients/" + esc(api) + "/roles/" + esc(rol)}); err != nil {
				return err
			}
			if _, err := c.hacer(ctx, peticion{op: "rol del grupo", metodo: http.MethodPost, idempotente: true,
				ruta: base + "/" + esc(g) + "/role-mappings/clients/" + esc(api), cuerpo: []any{rep}}); err != nil {
				return err
			}
		}
		return nil
	})
}

// OperacionDeUsuario: atributo creado_por_op.
func (c *Cliente) OperacionDeUsuario(ctx context.Context, id string) (string, error) {
	u, err := c.leerUsuario(ctx, id)
	if err != nil {
		return "", err
	}
	return atributo(u, attrOp), nil
}
