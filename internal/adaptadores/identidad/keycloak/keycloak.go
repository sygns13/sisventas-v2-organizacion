package keycloak

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

var _ aplicacion.IdentidadPort = (*Cliente)(nil)

// Prefijo de los grupos de organización con los roles por empresa (R54).
const prefijoGrupo = "rol-"

const (
	accionVerificar  = "VERIFY_EMAIL"
	accionPassword   = "UPDATE_PASSWORD"
	accionTOTP       = "CONFIGURE_TOTP"
	attrOp           = "creado_por_op"
	attrMfa          = "mfa_requerido"
	attrMfaOrg       = "mfa_obligatorio_admins"
	tamanoPaginaOrgs = 100
)

func esc(s string) string { return url.PathEscape(s) }

// cacheOrgs: alias (tenant_id) → id de la organización en KC. El id no
// cambia mientras la organización exista; si da 404 se vuelve a buscar.
type cacheOrgs struct {
	mu  sync.Mutex
	ids map[string]string
}

// organizacion devuelve el id de la organización del tenant (alias, R46).
// La Admin API no filtra por alias (spike a2): pagina la lista (con
// view-organizations, R205) y guarda el resultado.
func (c *Cliente) organizacion(ctx context.Context, tenantID uuid.UUID) (string, error) {
	alias := tenantID.String()
	c.orgs.mu.Lock()
	id, ok := c.orgs.ids[alias]
	c.orgs.mu.Unlock()
	if ok {
		return id, nil
	}
	for primero := 0; ; primero += tamanoPaginaOrgs {
		var orgs []struct {
			ID    string `json:"id"`
			Alias string `json:"alias"`
		}
		if _, err := c.hacer(ctx, peticion{op: "organizaciones", metodo: http.MethodGet, idempotente: true, salida: &orgs,
			ruta: "/organizations?briefRepresentation=true&first=" + strconv.Itoa(primero) + "&max=" + strconv.Itoa(tamanoPaginaOrgs)}); err != nil {
			return "", err
		}
		for _, o := range orgs {
			if o.Alias == alias {
				c.orgs.mu.Lock()
				c.orgs.ids[alias] = o.ID
				c.orgs.mu.Unlock()
				return o.ID, nil
			}
		}
		if len(orgs) < tamanoPaginaOrgs {
			return "", fmt.Errorf("keycloak: organización del tenant %s: %w", alias, dominio.ErrNoEncontrado)
		}
	}
}

// olvidarOrganizacion: el id guardado ya no existe (organización recreada).
func (c *Cliente) olvidarOrganizacion(tenantID uuid.UUID) {
	c.orgs.mu.Lock()
	delete(c.orgs.ids, tenantID.String())
	c.orgs.mu.Unlock()
}

// enOrganizacion ejecuta fn con el id de la organización; si la organización
// guardada ya no existe (404), la busca otra vez y reintenta una vez.
func (c *Cliente) enOrganizacion(ctx context.Context, tenantID uuid.UUID, fn func(org string) error) error {
	org, err := c.organizacion(ctx, tenantID)
	if err != nil {
		return err
	}
	err = fn(org)
	if !errors.Is(err, dominio.ErrNoEncontrado) {
		return err
	}
	c.olvidarOrganizacion(tenantID)
	org2, err2 := c.organizacion(ctx, tenantID)
	if err2 != nil || org2 == org {
		return err
	}
	return fn(org2)
}

// grupos: nombre → id de los grupos rol-* de la organización.
func (c *Cliente) grupos(ctx context.Context, org string) (map[string]string, error) {
	var gs []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if _, err := c.hacer(ctx, peticion{op: "grupos", metodo: http.MethodGet, idempotente: true, salida: &gs,
		ruta: "/organizations/" + esc(org) + "/groups?briefRepresentation=true&max=1000"}); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(gs))
	for _, g := range gs {
		if strings.HasPrefix(g.Name, prefijoGrupo) {
			out[strings.TrimPrefix(g.Name, prefijoGrupo)] = g.ID
		}
	}
	return out, nil
}

// RolesSinGrupo devuelve los roles sin grupo rol-<rol> en la organización.
func (c *Cliente) RolesSinGrupo(ctx context.Context, tenantID uuid.UUID, roles []string) ([]string, error) {
	var faltan []string
	err := c.enOrganizacion(ctx, tenantID, func(org string) error {
		gs, err := c.grupos(ctx, org)
		if err != nil {
			return err
		}
		faltan = nil
		for _, r := range roles {
			if _, ok := gs[r]; !ok {
				faltan = append(faltan, r)
			}
		}
		return nil
	})
	return faltan, err
}

// usuarioRep: representación del usuario; se lee y se devuelve completa en
// los PUT (un PUT parcial podría borrar atributos del perfil).
type usuarioRep map[string]any

func (c *Cliente) leerUsuario(ctx context.Context, id string) (usuarioRep, error) {
	var u usuarioRep
	_, err := c.hacer(ctx, peticion{op: "leer usuario", metodo: http.MethodGet, ruta: "/users/" + esc(id),
		idempotente: true, salida: &u})
	return u, err
}

func (c *Cliente) guardarUsuario(ctx context.Context, op, id string, u usuarioRep) error {
	delete(u, "access")
	_, err := c.hacer(ctx, peticion{op: op, metodo: http.MethodPut, ruta: "/users/" + esc(id), cuerpo: u, idempotente: true})
	return err
}

// modificarUsuario: GET + cambio + PUT de la representación completa.
func (c *Cliente) modificarUsuario(ctx context.Context, op, id string, fn func(u usuarioRep)) error {
	u, err := c.leerUsuario(ctx, id)
	if err != nil {
		return err
	}
	fn(u)
	return c.guardarUsuario(ctx, op, id, u)
}

func atributos(u usuarioRep) map[string]any {
	a, _ := u["attributes"].(map[string]any)
	if a == nil {
		a = map[string]any{}
		u["attributes"] = a
	}
	return a
}

func atributo(u usuarioRep, nombre string) string {
	if v, ok := atributos(u)[nombre].([]any); ok && len(v) > 0 {
		s, _ := v[0].(string)
		return s
	}
	return ""
}

// FijarMfaRequerido fija el atributo de usuario mfa_requerido (R48).
func (c *Cliente) FijarMfaRequerido(ctx context.Context, usuario string, requerido bool) error {
	return c.modificarUsuario(ctx, "fijar mfa_requerido", usuario, func(u usuarioRep) {
		atributos(u)[attrMfa] = []string{strconv.FormatBool(requerido)}
	})
}

// FijarMfaOrganizacion fija el atributo informativo de la organización.
func (c *Cliente) FijarMfaOrganizacion(ctx context.Context, tenantID uuid.UUID, obligatorio bool) error {
	return c.enOrganizacion(ctx, tenantID, func(org string) error {
		var o map[string]any
		if _, err := c.hacer(ctx, peticion{op: "leer organización", metodo: http.MethodGet, idempotente: true,
			ruta: "/organizations/" + esc(org), salida: &o}); err != nil {
			return err
		}
		a, _ := o["attributes"].(map[string]any)
		if a == nil {
			a = map[string]any{}
		}
		a[attrMfaOrg] = []string{strconv.FormatBool(obligatorio)}
		o["attributes"] = a
		_, err := c.hacer(ctx, peticion{op: "fijar mfa organización", metodo: http.MethodPut, idempotente: true,
			ruta: "/organizations/" + esc(org), cuerpo: o})
		return err
	})
}

// CrearUsuario crea el usuario (username = email, IDN-R5) habilitado, sin
// credenciales, con creado_por_op y mfa_requerido. No se reintenta (no es
// idempotente); si la respuesta se pierde, busca por email un usuario con
// el mismo creado_por_op (lo creó esta llamada).
func (c *Cliente) CrearUsuario(ctx context.Context, u aplicacion.UsuarioIdP) (string, error) {
	rep := map[string]any{
		"username": u.Email, "email": u.Email, "firstName": u.Nombres, "lastName": u.Apellidos,
		"enabled": true, "emailVerified": false,
		"attributes": map[string][]string{attrOp: {u.Op}, attrMfa: {strconv.FormatBool(u.MfaRequerido)}},
	}
	cab, err := c.hacer(ctx, peticion{op: "crear usuario", metodo: http.MethodPost, ruta: "/users", cuerpo: rep})
	switch {
	case estadoHTTP(err) == http.StatusConflict:
		return "", aplicacion.ErrEmailEnIdP
	case err != nil && reintentable(err):
		if id, e := c.BuscarPorEmail(ctx, u.Email); e == nil {
			if r, e := c.leerUsuario(ctx, id); e == nil && atributo(r, attrOp) == u.Op {
				return id, nil
			}
		}
		return "", err
	case err != nil:
		return "", err
	}
	id := path.Base(cab.Get("Location"))
	if _, e := uuid.Parse(id); e != nil {
		return "", fmt.Errorf("keycloak crear usuario: Location inesperada %q", cab.Get("Location"))
	}
	return id, nil
}

// BuscarPorEmail devuelve el id del usuario con ese email (exacto).
func (c *Cliente) BuscarPorEmail(ctx context.Context, email string) (string, error) {
	var us []struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	if _, err := c.hacer(ctx, peticion{op: "buscar usuario", metodo: http.MethodGet, idempotente: true, salida: &us,
		ruta: "/users?exact=true&briefRepresentation=true&email=" + url.QueryEscape(email)}); err != nil {
		return "", err
	}
	for _, u := range us {
		if strings.EqualFold(u.Email, email) {
			return u.ID, nil
		}
	}
	return "", fmt.Errorf("keycloak buscar usuario: %w", dominio.ErrNoEncontrado)
}

// BorrarUsuarioCreado borra el usuario solo si su creado_por_op es op.
func (c *Cliente) BorrarUsuarioCreado(ctx context.Context, id, op string) error {
	u, err := c.leerUsuario(ctx, id)
	if errors.Is(err, dominio.ErrNoEncontrado) {
		return nil
	}
	if err != nil {
		return err
	}
	if atributo(u, attrOp) != op {
		return fmt.Errorf("keycloak: usuario %s, operación %s: %w", id, op, aplicacion.ErrOtraOperacion)
	}
	_, err = c.hacer(ctx, peticion{op: "borrar usuario", metodo: http.MethodDelete, ruta: "/users/" + esc(id),
		idempotente: true, ok: []int{http.StatusNotFound}})
	return err
}

// AgregarMiembro agrega la membresía (ya miembro: 409, es éxito).
func (c *Cliente) AgregarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error {
	return c.enOrganizacion(ctx, tenantID, func(org string) error {
		_, err := c.hacer(ctx, peticion{op: "agregar miembro", metodo: http.MethodPost, idempotente: true,
			ruta: "/organizations/" + esc(org) + "/members", cuerpo: id, ok: []int{http.StatusConflict}})
		return err
	})
}

// QuitarMiembro quita la membresía (no miembro: éxito).
func (c *Cliente) QuitarMiembro(ctx context.Context, tenantID uuid.UUID, id string) error {
	return c.enOrganizacion(ctx, tenantID, func(org string) error {
		_, err := c.hacer(ctx, peticion{op: "quitar miembro", metodo: http.MethodDelete, idempotente: true,
			ruta: "/organizations/" + esc(org) + "/members/" + esc(id), ok: []int{http.StatusNotFound}})
		// 404 del miembro también puede ser "organización inexistente": la
		// organización existe (se acaba de resolver), así que es "no miembro".
		return err
	})
}

// CambiarRoles: PUT/DELETE en los grupos rol-* de la organización (R54; no
// role mappings directos, que valdrían en todas sus empresas).
func (c *Cliente) CambiarRoles(ctx context.Context, tenantID uuid.UUID, id string, agregar, quitar []string) error {
	if len(agregar)+len(quitar) == 0 {
		return nil
	}
	return c.enOrganizacion(ctx, tenantID, func(org string) error {
		gs, err := c.grupos(ctx, org)
		if err != nil {
			return err
		}
		for _, r := range agregar {
			g, ok := gs[r]
			if !ok {
				return fmt.Errorf("%w: %s", aplicacion.ErrRolSinGrupo, r)
			}
			// 409 = ya es miembro (KC 26.8): el PUT se reintenta y el alta se
			// reanuda, así que "ya estaba" es éxito.
			if _, err := c.hacer(ctx, peticion{op: "agregar a grupo", metodo: http.MethodPut, idempotente: true,
				ruta: "/organizations/" + esc(org) + "/groups/" + esc(g) + "/members/" + esc(id),
				ok:   []int{http.StatusConflict}}); err != nil {
				return err
			}
		}
		for _, r := range quitar {
			g, ok := gs[r]
			if !ok {
				continue
			}
			if _, err := c.hacer(ctx, peticion{op: "quitar de grupo", metodo: http.MethodDelete, idempotente: true,
				ruta: "/organizations/" + esc(org) + "/groups/" + esc(g) + "/members/" + esc(id),
				ok:   []int{http.StatusNotFound}}); err != nil {
				return err
			}
		}
		return nil
	})
}

// EnviarInvitacion: execute-actions-email. No se reintenta (reenviaría el
// correo).
func (c *Cliente) EnviarInvitacion(ctx context.Context, id string, totp bool) error {
	acciones := []string{accionVerificar, accionPassword}
	if totp {
		acciones = append(acciones, accionTOTP)
	}
	q := url.Values{"client_id": {c.cfg.ClienteSPA}, "redirect_uri": {c.cfg.RedirectURI},
		"lifespan": {strconv.Itoa(int(c.cfg.VigenciaInvitacion / time.Second))}}
	_, err := c.hacer(ctx, peticion{op: "enviar invitación", metodo: http.MethodPut,
		ruta: "/users/" + esc(id) + "/execute-actions-email?" + q.Encode(), cuerpo: acciones})
	return err
}

type credencial struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

func (c *Cliente) credenciales(ctx context.Context, id string) ([]credencial, error) {
	var cs []credencial
	_, err := c.hacer(ctx, peticion{op: "credenciales", metodo: http.MethodGet, idempotente: true, salida: &cs,
		ruta: "/users/" + esc(id) + "/credentials"})
	return cs, err
}

// EstadoUsuario: habilitado; pendiente si no verificó el email o no tiene
// contraseña (la invitación no fija acciones requeridas en el usuario: las
// lleva el enlace del correo).
func (c *Cliente) EstadoUsuario(ctx context.Context, id string) (aplicacion.EstadoIdP, error) {
	u, err := c.leerUsuario(ctx, id)
	if err != nil {
		return aplicacion.EstadoIdP{}, err
	}
	cs, err := c.credenciales(ctx, id)
	if err != nil {
		return aplicacion.EstadoIdP{}, err
	}
	habilitado, _ := u["enabled"].(bool)
	verificado, _ := u["emailVerified"].(bool)
	conPassword := slices.ContainsFunc(cs, func(c credencial) bool { return c.Type == "password" })
	return aplicacion.EstadoIdP{Habilitado: habilitado, Pendiente: !verificado || !conPassword}, nil
}

// Habilitar fija enabled.
func (c *Cliente) Habilitar(ctx context.Context, id string, habilitado bool) error {
	return c.modificarUsuario(ctx, "habilitar usuario", id, func(u usuarioRep) { u["enabled"] = habilitado })
}

// CerrarSesiones: logout (revoca sesiones y refresh tokens).
func (c *Cliente) CerrarSesiones(ctx context.Context, id string) error {
	_, err := c.hacer(ctx, peticion{op: "cerrar sesiones", metodo: http.MethodPost, idempotente: true,
		ruta: "/users/" + esc(id) + "/logout"})
	return err
}

// EmpresasDelUsuario: alias (tenant_id) de sus organizaciones.
func (c *Cliente) EmpresasDelUsuario(ctx context.Context, id string) ([]uuid.UUID, error) {
	var orgs []struct {
		Alias string `json:"alias"`
	}
	if _, err := c.hacer(ctx, peticion{op: "empresas del usuario", metodo: http.MethodGet, idempotente: true, salida: &orgs,
		ruta: "/organizations/members/" + esc(id) + "/organizations?briefRepresentation=true"}); err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, 0, len(orgs))
	for _, o := range orgs {
		if t, err := uuid.Parse(o.Alias); err == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

// RestablecerOTP borra las credenciales OTP y agrega CONFIGURE_TOTP a las
// acciones requeridas (02 H-IDN-09).
func (c *Cliente) RestablecerOTP(ctx context.Context, id string) error {
	cs, err := c.credenciales(ctx, id)
	if err != nil {
		return err
	}
	for _, cr := range cs {
		if cr.Type != "otp" {
			continue
		}
		if _, err := c.hacer(ctx, peticion{op: "borrar OTP", metodo: http.MethodDelete, idempotente: true,
			ruta: "/users/" + esc(id) + "/credentials/" + esc(cr.ID), ok: []int{http.StatusNotFound}}); err != nil {
			return err
		}
	}
	return c.modificarUsuario(ctx, "exigir TOTP", id, func(u usuarioRep) {
		var acciones []any
		if v, ok := u["requiredActions"].([]any); ok {
			acciones = v
		}
		if !slices.Contains(acciones, any(accionTOTP)) {
			acciones = append(acciones, accionTOTP)
		}
		u["requiredActions"] = acciones
	})
}

// tamanoPaginaMiembros: página de los listados de miembros.
const tamanoPaginaMiembros = 100

type miembroRep struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	Enabled bool   `json:"enabled"`
}

// paginarMiembros recorre un listado de usuarios paginado (first/max).
func (c *Cliente) paginarMiembros(ctx context.Context, op, ruta string, fn func(m miembroRep)) error {
	for primero := 0; ; primero += tamanoPaginaMiembros {
		var ms []miembroRep
		if _, err := c.hacer(ctx, peticion{op: op, metodo: http.MethodGet, idempotente: true, salida: &ms,
			ruta: ruta + "?briefRepresentation=true&first=" + strconv.Itoa(primero) + "&max=" + strconv.Itoa(tamanoPaginaMiembros)}); err != nil {
			return err
		}
		for _, m := range ms {
			fn(m)
		}
		if len(ms) < tamanoPaginaMiembros {
			return nil
		}
	}
}

// MiembrosOrganizacion: miembros de la organización del tenant (id, email y
// enabled) con sus roles en ella: los grupos rol-* de los que son miembros
// (R54). Con view-users y view-organizations (R205) los listados no salen
// filtrados por FGAP.
func (c *Cliente) MiembrosOrganizacion(ctx context.Context, tenantID uuid.UUID) ([]dominio.MiembroIdP, error) {
	var out []dominio.MiembroIdP
	err := c.enOrganizacion(ctx, tenantID, func(org string) error {
		out = nil
		indice := map[string]int{}
		base := "/organizations/" + esc(org)
		if err := c.paginarMiembros(ctx, "miembros", base+"/members", func(m miembroRep) {
			indice[m.ID] = len(out)
			out = append(out, dominio.MiembroIdP{ID: m.ID, Email: m.Email, Habilitado: m.Enabled})
		}); err != nil {
			return err
		}
		gs, err := c.grupos(ctx, org)
		if err != nil {
			return err
		}
		for _, rol := range slices.Sorted(maps.Keys(gs)) {
			if err := c.paginarMiembros(ctx, "miembros del grupo", base+"/groups/"+esc(gs[rol])+"/members", func(m miembroRep) {
				// Un miembro del grupo que no es de la organización no tiene el rol en ella.
				if i, ok := indice[m.ID]; ok {
					out[i].Roles = append(out[i].Roles, rol)
				}
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
