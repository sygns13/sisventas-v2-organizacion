package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func (f *falso) usuario(ctx context.Context, a aplicacion.Actor, id, accion string) {
	f.registrar(ctx, a.Sub)
	f.actorU, f.idU, f.accion = a, id, accion
}

func (f *falso) CrearUsuario(ctx context.Context, a aplicacion.Actor, n dominio.UsuarioNuevo) (aplicacion.UsuarioCreado, error) {
	f.usuario(ctx, a, "", "crear")
	f.nuevo = n
	u := dominio.NuevoUsuario("", n)
	u.ID, u.Estado = usuarioID, dominio.EstadoInvitado
	return aplicacion.UsuarioCreado{Usuario: u, YaRegistrado: f.yaEnIdP}, f.err
}

func (f *falso) ModificarUsuario(ctx context.Context, a aplicacion.Actor, id string, version int, d dominio.DatosUsuario) (dominio.UsuarioEmpresa, error) {
	f.usuario(ctx, a, id, "modificar")
	f.version, f.datosU = version, d
	u := dominio.UsuarioEmpresa{ID: id, Email: "ana@empresa.pe", Estado: dominio.EstadoActivo, Version: version}.Modificar(d)
	return u, f.err
}

func (f *falso) ActivarUsuario(ctx context.Context, a aplicacion.Actor, id string) error {
	f.usuario(ctx, a, id, "activar")
	return f.err
}

func (f *falso) DesactivarUsuario(ctx context.Context, a aplicacion.Actor, id string) error {
	f.usuario(ctx, a, id, "desactivar")
	return f.err
}

func (f *falso) ReenviarInvitacion(ctx context.Context, a aplicacion.Actor, id string) error {
	f.usuario(ctx, a, id, "reenviar")
	return f.err
}

func (f *falso) RestablecerMfa(ctx context.Context, a aplicacion.Actor, id string) error {
	f.usuario(ctx, a, id, "restablecer-mfa")
	return f.err
}

const usuarioID = "7d1f2c3a-4b5e-4f60-8a71-92b3c4d5e6f7"

const usuarioOK = `{"email":"Vendedor1@Empresa.pe","nombres":"Ana","apellidos":"Pérez Ruiz","tipoDocumento":"1",
  "numeroDocumento":"40000000","telefono":"999000000","roles":["vendedor"],
  "establecimientos":{"todos":false,"ids":["01938f00-0000-7000-8000-0000000a0000"]}}`

const cambioOK = `{"nombres":"Ana","apellidos":"Pérez","tipoDocumento":null,"numeroDocumento":null,"telefono":null,
  "roles":["vendedor","cajero"],"establecimientos":{"todos":true,"ids":[]}}`

func TestCrearUsuario_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	p.org.yaEnIdP = true
	token := p.idp.Firmar(p.idp.Usuario(testkit.TenantA, "empresa-admin").Con("sub", "sub-admin"))
	rec := p.llamar(t, http.MethodPost, "/usuarios", token, usuarioOK, nil)
	if rec.Code != http.StatusCreated || rec.Header().Get("Location") != "/api/organizacion/usuarios/"+usuarioID ||
		rec.Header().Get("ETag") != `"1"` || p.idem != 1 {
		t.Fatalf("estado %d %v idem=%d: %s", rec.Code, rec.Header(), p.idem, rec.Body)
	}
	var cuerpo map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &cuerpo)
	if cuerpo["yaRegistradoEnIdp"] != true || cuerpo["estado"] != "INVITADO" || cuerpo["id"] != usuarioID ||
		fmt.Sprint(cuerpo["establecimientoIds"]) != "[01938f00-0000-7000-8000-0000000a0000]" {
		t.Fatalf("cuerpo %v", cuerpo)
	}
	f := p.org
	if f.actorU.Sub != "sub-admin" || !slices.Equal(f.actorU.Roles, []string{"empresa-admin"}) || f.tenant != testkit.TenantA ||
		f.nuevo.Email != "Vendedor1@Empresa.pe" || *f.nuevo.NumeroDocumento != "40000000" || f.nuevo.Establecimientos.Todos {
		t.Fatalf("llegó %+v %+v", f.actorU, f.nuevo)
	}
}

func TestCrearUsuario_PeticionInvalida(t *testing.T) {
	for nombre, c := range map[string]struct {
		cuerpo string
		campos []string
	}{
		"contraseña": {`{"email":"a@b.pe","nombres":"A","apellidos":"B","roles":["vendedor"],
			"establecimientos":{"todos":true,"ids":[]},"password":"x"}`, []string{"password"}},
		"tenant en el cuerpo": {`{"email":"a@b.pe","nombres":"A","apellidos":"B","roles":["vendedor"],
			"establecimientos":{"todos":true,"ids":[]},"tenantId":"x"}`, []string{"tenantId"}},
		"faltan obligatorios": {`{}`, []string{"apellidos", "email", "establecimientos", "nombres", "roles"}},
		"asignación incompleta": {`{"email":"a@b.pe","nombres":"A","apellidos":"B","roles":["vendedor"],
			"establecimientos":{"todos":true}}`, []string{"establecimientos"}},
	} {
		t.Run(nombre, func(t *testing.T) {
			p := nuevaPrueba(t)
			errs := errores(t, p.llamar(t, http.MethodPost, "/usuarios", p.admin(), c.cuerpo, nil))
			for _, campo := range c.campos {
				if errs[campo] == nil {
					t.Errorf("falta errors[%s]: %v", campo, errs)
				}
			}
			if p.org.llamadas != 0 {
				t.Fatal("no debió llegar al caso de uso")
			}
		})
	}
}

// Un id de establecimiento que no es UUID no decodifica: 400 (como el resto
// de los valores con formato).
func TestCrearUsuario_IDInvalido(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPost, "/usuarios", p.admin(), `{"email":"a@b.pe","nombres":"A","apellidos":"B",
		"roles":["vendedor"],"establecimientos":{"todos":false,"ids":["x"]}}`, nil)
	if rec.Code != http.StatusBadRequest || p.org.llamadas != 0 {
		t.Fatalf("estado %d: %s", rec.Code, rec.Body)
	}
}

func TestModificarUsuario_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	rec := p.llamar(t, http.MethodPut, "/usuarios/"+usuarioID, p.admin(), cambioOK, map[string]string{"If-Match": `"3"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"4"` || p.idem != 0 {
		t.Fatalf("estado %d %v: %s", rec.Code, rec.Header(), rec.Body)
	}
	if p.org.idU != usuarioID || p.org.version != 3 || !p.org.datosU.Establecimientos.Todos || p.org.datosU.TipoDocumento != nil {
		t.Fatalf("llegó %+v", p.org)
	}
	for nombre, c := range map[string]struct {
		ruta, cuerpo string
		cab          map[string]string
		want         int
	}{
		"sin If-Match": {"/usuarios/" + usuarioID, cambioOK, nil, http.StatusBadRequest},
		"id no UUID":   {"/usuarios/abc", cambioOK, map[string]string{"If-Match": `"1"`}, http.StatusNotFound},
		"email no se cambia": {"/usuarios/" + usuarioID, `{"email":"x@y.pe"}`, map[string]string{"If-Match": `"1"`},
			http.StatusUnprocessableEntity},
	} {
		t.Run(nombre, func(t *testing.T) {
			if rec := p.llamar(t, http.MethodPut, c.ruta, p.admin(), c.cuerpo, c.cab); rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d: %s", rec.Code, c.want, rec.Body)
			}
		})
	}
}

func TestAccionesUsuario_HTTP(t *testing.T) {
	for ruta, accion := range map[string]string{
		"activar": "activar", "desactivar": "desactivar", "reenviar-invitacion": "reenviar", "restablecer-mfa": "restablecer-mfa",
	} {
		t.Run(ruta, func(t *testing.T) {
			p := nuevaPrueba(t)
			rec := p.llamar(t, http.MethodPost, "/usuarios/"+usuarioID+"/"+ruta, p.admin(), "", nil)
			if rec.Code != http.StatusNoContent || p.org.accion != accion || p.org.idU != usuarioID {
				t.Fatalf("estado %d acción %q: %s", rec.Code, p.org.accion, rec.Body)
			}
			if rec := p.llamar(t, http.MethodPost, "/usuarios/no-uuid/"+ruta, p.admin(), "", nil); rec.Code != http.StatusNotFound {
				t.Fatalf("id inválido: %d", rec.Code)
			}
		})
	}
}

// IDN-R4 → 403; email ya en la empresa → 409; IdP caído → 503.
func TestErroresUsuarios(t *testing.T) {
	for nombre, c := range map[string]struct {
		err  error
		want int
	}{
		"rol no permitido": {dominio.ErrRolNoPermitido, http.StatusForbidden},
		"duplicado":        {fmt.Errorf("%w: email", dominio.ErrDuplicado), http.StatusConflict},
		"IdP":              {fmt.Errorf("%w: x", aplicacion.ErrIdentidad), http.StatusServiceUnavailable},
	} {
		t.Run(nombre, func(t *testing.T) {
			p := nuevaPrueba(t)
			p.org.err = c.err
			if rec := p.llamar(t, http.MethodPost, "/usuarios", p.admin(), usuarioOK, nil); rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d", rec.Code, c.want)
			}
		})
	}
}

// Un vendedor (sin usuarios:gestionar) recibe 403 sin llegar al caso de uso
// ni consumir la clave de idempotencia.
func TestRutas_PermisoGestionarUsuarios(t *testing.T) {
	p := nuevaPrueba(t)
	vendedor := p.idp.Firmar(p.idp.Usuario(testkit.TenantA, "vendedor"))
	id := uuid.NewString()
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodPost, "/usuarios"},
		{http.MethodPut, "/usuarios/" + id},
		{http.MethodPost, "/usuarios/" + id + "/activar"},
		{http.MethodPost, "/usuarios/" + id + "/desactivar"},
		{http.MethodPost, "/usuarios/" + id + "/reenviar-invitacion"},
		{http.MethodPost, "/usuarios/" + id + "/restablecer-mfa"},
	} {
		if rec := p.llamar(t, c.metodo, c.ruta, vendedor, usuarioOK, map[string]string{"If-Match": `"1"`}); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: estado %d, se esperaba 403", c.metodo, c.ruta, rec.Code)
		}
	}
	if p.org.llamadas != 0 || p.idem != 0 {
		t.Fatal("un 403 no debe llegar a los casos de uso ni consumir la clave de idempotencia")
	}
	// Sin DELETE ni GET (lecturas por GraphQL): 405.
	for _, m := range []string{http.MethodDelete, http.MethodGet} {
		if rec := p.llamar(t, m, "/usuarios/"+id, p.admin(), "", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d, se esperaba 405", m, rec.Code)
		}
	}
}
