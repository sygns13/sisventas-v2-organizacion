package integracion_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-organizacion/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
)

// Usuarios de la empresa (03-organizacion T6) con PostgreSQL real y el doble
// del IdP: alta en dos tx con compensación, RLS, índices parciales,
// auditoría, eventos contra su JSON Schema y kit de seguridad.

func (a *api) owner(tid uuid.UUID) string {
	return a.idp.Firmar(a.idp.Usuario(tid, "empresa-owner").Con("sub", "sub-owner-"+tid.String()[34:]))
}

func cuerpoUsuario(email string, roles []string, ests []uuid.UUID, dni string) string {
	m := map[string]any{"email": email, "nombres": "Ana", "apellidos": "Pérez", "roles": roles,
		"establecimientos": map[string]any{"todos": len(ests) == 0, "ids": ests}}
	if ests == nil {
		m["establecimientos"] = map[string]any{"todos": true, "ids": []string{}}
	}
	if dni != "" {
		m["tipoDocumento"], m["numeroDocumento"] = "1", dni
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (a *api) crearUsuario(t *testing.T, token, cuerpo string) resp {
	t.Helper()
	return a.llamar(t, http.MethodPost, "/usuarios", token, cuerpo, "Idempotency-Key", uuid.NewString())
}

type filaUsuario struct {
	estado  string
	roles   []string
	version int
	ests    int
}

// leerUsuario del tenant A (un mismo sub puede estar en varias empresas, R58).
func (a *api) leerUsuario(t *testing.T, id string) (filaUsuario, bool) {
	t.Helper()
	var f filaUsuario
	err := a.plat.QueryRow(t.Context(), `SELECT estado, roles, version,
	        (SELECT count(*) FROM usuario_establecimientos ue WHERE ue.usuario_id = u.id AND ue.tenant_id = u.tenant_id)
	        FROM usuarios_empresa u WHERE id = $1 AND tenant_id = $2`, id, testkit.TenantA).Scan(&f.estado, &f.roles, &f.version, &f.ests)
	return f, err == nil
}

func (a *api) estadosPorEmail(t *testing.T, email string) []string {
	t.Helper()
	filas, err := a.plat.Query(t.Context(), `SELECT estado FROM usuarios_empresa WHERE email = $1 ORDER BY creado_en`, email)
	if err != nil {
		t.Fatal(err)
	}
	defer filas.Close()
	var out []string
	for filas.Next() {
		var e string
		_ = filas.Scan(&e)
		out = append(out, e)
	}
	return out
}

func TestUsuarios_Ciclo(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	clave := uuid.NewString()
	cuerpo := cuerpoUsuario("Vendedor1@Andina.pe", []string{"vendedor"}, []uuid.UUID{principal(tA)}, "40000001")
	r := a.llamar(t, http.MethodPost, "/usuarios", a.admin(tA), cuerpo, "Idempotency-Key", clave).estado(http.StatusCreated)
	m := r.json()
	id := m["id"].(string)
	if m["estado"] != "INVITADO" || m["email"] != "vendedor1@andina.pe" || m["yaRegistradoEnIdp"] != false ||
		r.Header().Get("Location") != httpapi.Prefijo+"/usuarios/"+id || r.Header().Get("ETag") != `"1"` {
		t.Fatalf("respuesta %v %v", m, r.Header())
	}
	if f, ok := a.leerUsuario(t, id); !ok || f.estado != "INVITADO" || f.ests != 1 || !slices.Equal(f.roles, []string{"vendedor"}) {
		t.Fatalf("fila %+v", f)
	}
	c, ok := a.identidad.Cuenta(id)
	if !ok || c.Invitaciones != 1 || !slices.Equal(c.Empresas[tA], []string{"vendedor"}) {
		t.Fatalf("IdP %+v", c)
	}
	// Reintento con la misma clave: misma respuesta, sin otra cuenta ni otro evento.
	r2 := a.llamar(t, http.MethodPost, "/usuarios", a.admin(tA), cuerpo, "Idempotency-Key", clave).estado(http.StatusCreated)
	if r2.json()["id"] != id || a.identidad.Cuentas() != 1 || len(a.eventosDe(t, aplicacion.TipoUsuarioEmpresaRegistrado)) != 1 {
		t.Fatal("la idempotencia no debe repetir el alta")
	}

	// 409 email ya en la empresa (sin distinguir mayúsculas); 422 DNI repetido.
	a.crearUsuario(t, a.admin(tA), cuerpoUsuario("VENDEDOR1@andina.pe", []string{"cajero"}, nil, "")).estado(http.StatusConflict)
	if errs := a.crearUsuario(t, a.admin(tA), cuerpoUsuario("otro@andina.pe", []string{"cajero"}, nil, "40000001")).errores(); errs["numeroDocumento"] == nil {
		t.Fatalf("documento repetido: %v", errs)
	}
	// El mismo email y DNI en la empresa B: permitido (unicidad por tenant);
	// es la misma cuenta del IdP (R58): sin invitación nueva.
	rb := a.crearUsuario(t, a.admin(testkit.TenantB), cuerpoUsuario("Vendedor1@Andina.pe", []string{"vendedor"},
		[]uuid.UUID{principal(testkit.TenantB)}, "40000001")).estado(http.StatusCreated).json()
	if rb["id"] != id || rb["yaRegistradoEnIdp"] != true || a.identidad.Cuentas() != 1 {
		t.Fatalf("R58: %v", rb)
	}

	// Modificar: roles y establecimientos.
	cambio := `{"nombres":"Ana María","apellidos":"Pérez","tipoDocumento":"1","numeroDocumento":"40000001","telefono":null,
	  "roles":["vendedor","cajero"],"establecimientos":{"todos":true,"ids":[]}}`
	a.llamar(t, http.MethodPut, "/usuarios/"+id, a.admin(tA), cambio, "If-Match", `"2"`).estado(http.StatusPreconditionFailed)
	r = a.llamar(t, http.MethodPut, "/usuarios/"+id, a.admin(tA), cambio, "If-Match", `"1"`).estado(http.StatusOK)
	if r.Header().Get("ETag") != `"2"` || r.json()["todosEstablecimientos"] != true {
		t.Fatalf("modificar: %s", r.Body)
	}
	if f, _ := a.leerUsuario(t, id); f.ests != 0 || f.version != 2 || !slices.Equal(f.roles, []string{"vendedor", "cajero"}) {
		t.Fatalf("fila %+v", f)
	}

	// Desactivar / activar / reenviar / restablecer.
	a.llamar(t, http.MethodPost, "/usuarios/"+id+"/reenviar-invitacion", a.admin(tA), "").estado(http.StatusNoContent)
	a.llamar(t, http.MethodPost, "/usuarios/"+id+"/restablecer-mfa", a.admin(tA), "").estado(http.StatusNoContent)
	a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", a.admin(tA), "").estado(http.StatusNoContent)
	if f, _ := a.leerUsuario(t, id); f.estado != "INACTIVO" || f.version != 3 {
		t.Fatalf("desactivar: %+v", f)
	}
	// Sigue en la empresa B: habilitado, solo pierde los grupos de A (decisión de T6).
	if c, _ := a.identidad.Cuenta(id); !c.Habilitado || len(c.Empresas[tA]) != 0 || len(c.Empresas[testkit.TenantB]) != 1 {
		t.Fatalf("IdP tras desactivar: %+v", c)
	}
	a.llamar(t, http.MethodPost, "/usuarios/"+id+"/activar", a.admin(tA), "").estado(http.StatusNoContent)
	if f, _ := a.leerUsuario(t, id); f.estado != "INVITADO" || f.version != 4 {
		t.Fatalf("activar: %+v", f)
	}

	tipos := []string{}
	for _, e := range a.eventos(t) {
		if e.tenant == tA {
			tipos = append(tipos, e.tipo)
		}
	}
	if !slices.Equal(tipos, []string{aplicacion.TipoUsuarioEmpresaRegistrado, aplicacion.TipoUsuarioEmpresaActualizado,
		aplicacion.TipoUsuarioEmpresaDesactivado, aplicacion.TipoUsuarioEmpresaActualizado}) {
		t.Fatalf("eventos %v", tipos)
	}
	if aud := a.auditoria(t, tA, "usuario"); !slices.Equal(aud, []string{"CREAR", "MODIFICAR", "REENVIAR_INVITACION",
		"RESTABLECER_MFA", "DESACTIVAR", "ACTIVAR"}) {
		t.Fatalf("auditoría %v", aud)
	}
}

// IDN-R4 y ORG-R5 con la BD real.
func TestUsuarios_Reglas(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	// empresa-admin no asigna empresa-owner (403) y el alta no deja rastro.
	a.crearUsuario(t, a.admin(tA), cuerpoUsuario("socio@andina.pe", []string{"empresa-owner"}, nil, "")).estado(http.StatusForbidden)
	if len(a.estadosPorEmail(t, "socio@andina.pe")) != 0 || a.identidad.Cuentas() != 0 {
		t.Fatal("un 403 no debe dejar fila ni cuenta")
	}
	// El owner sí; es el único owner activo: no puede perder el rol ni desactivarse.
	id := a.crearUsuario(t, a.owner(tA), cuerpoUsuario("socio@andina.pe", []string{"empresa-owner"}, nil, "")).
		estado(http.StatusCreated).json()["id"].(string)
	sinOwner := `{"nombres":"A","apellidos":"B","roles":["empresa-admin"],"establecimientos":{"todos":true,"ids":[]}}`
	if errs := a.llamar(t, http.MethodPut, "/usuarios/"+id, a.owner(tA), sinOwner, "If-Match", `"1"`).errores(); errs["roles"] == nil {
		t.Fatalf("ORG-R5: %v", errs)
	}
	if errs := a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", a.owner(tA), "").errores(); errs["activo"] == nil {
		t.Fatalf("ORG-R5: %v", errs)
	}
	// Un empresa-admin no gestiona a un owner.
	a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", a.admin(tA), "").estado(http.StatusForbidden)
	// Nadie se desactiva a sí mismo.
	yo := a.idp.Firmar(a.idp.Usuario(tA, "empresa-owner").Con("sub", id))
	if errs := a.llamar(t, http.MethodPost, "/usuarios/"+id+"/desactivar", yo, "").errores(); errs["activo"] == nil {
		t.Fatalf("autodesactivación: %v", errs)
	}
	// Reenviar invitación a un ACTIVO: 422 (decisión de T6).
	a.exec(t, `UPDATE usuarios_empresa SET estado = 'ACTIVO' WHERE id = $1`, id)
	if errs := a.llamar(t, http.MethodPost, "/usuarios/"+id+"/reenviar-invitacion", a.owner(tA), "").errores(); errs["estado"] == nil {
		t.Fatalf("reenviar a ACTIVO: %v", errs)
	}
	// Establecimiento de otra empresa: 422 (RLS: no existe para A).
	if errs := a.crearUsuario(t, a.admin(tA), cuerpoUsuario("x@andina.pe", []string{"cajero"},
		[]uuid.UUID{principal(testkit.TenantB)}, "")).errores(); errs["establecimientos"] == nil {
		t.Fatalf("establecimiento ajeno: %v", errs)
	}
	// Rol sin grupo en la organización del IdP: 422 en roles.
	a.identidad.QuitarGrupo(tA, "almacenero")
	if errs := a.crearUsuario(t, a.admin(tA), cuerpoUsuario("y@andina.pe", []string{"almacenero"}, nil, "")).errores(); errs["roles"] == nil {
		t.Fatalf("rol sin grupo: %v", errs)
	}
}

// Fallo del IdP después del alta: compensación, fila FALLIDO, sin cuenta
// huérfana; el índice parcial permite reintentar con el mismo email y DNI.
func TestUsuarios_CompensacionSinHuerfanos(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	cuerpo := cuerpoUsuario("nuevo@andina.pe", []string{"vendedor"}, nil, "40000009")
	for _, paso := range []string{"CambiarRoles", "EnviarInvitacion"} {
		a.identidad.FallarEn(paso, errors.New("keycloak caído"))
		r := a.crearUsuario(t, a.admin(tA), cuerpo).estado(http.StatusServiceUnavailable)
		if r.Header().Get("Retry-After") == "" && r.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("503 RFC 9457: %v", r.Header())
		}
		a.identidad.FallarEn(paso, nil)
		if a.identidad.Cuentas() != 0 {
			t.Fatalf("%s: quedó una cuenta huérfana en el IdP", paso)
		}
	}
	if e := a.estadosPorEmail(t, "nuevo@andina.pe"); !slices.Equal(e, []string{"FALLIDO", "FALLIDO"}) {
		t.Fatalf("estados %v", e)
	}
	if len(a.eventosDe(t, aplicacion.TipoUsuarioEmpresaRegistrado)) != 0 || len(a.auditoria(t, tA, "usuario")) != 0 {
		t.Fatal("un alta fallida no publica ni audita")
	}
	a.crearUsuario(t, a.admin(tA), cuerpo).estado(http.StatusCreated)
	if e := a.estadosPorEmail(t, "nuevo@andina.pe"); !slices.Equal(e, []string{"FALLIDO", "FALLIDO", "INVITADO"}) {
		t.Fatalf("estados %v", e)
	}
	// Segunda barrera: el índice parcial rechaza un segundo vigente.
	_, err := a.plat.Exec(t.Context(), `INSERT INTO usuarios_empresa (id, tenant_id, email, nombres, apellidos, roles, estado)
	  VALUES ('otro', $1, 'NUEVO@andina.pe', 'A', 'B', ARRAY['cajero'], 'ACTIVO')`, tA)
	if err == nil {
		t.Fatal("el índice usuarios_empresa_email debe rechazar el duplicado")
	}
}

// Kit de seguridad en cada endpoint de usuarios; tenant cruzado → 404 sin
// tocar el usuario de A.
func TestSeguridad_EndpointsUsuarios(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearUsuario(t, a.admin(tA), cuerpoUsuario("v@andina.pe", []string{"vendedor"}, nil, "")).
		estado(http.StatusCreated).json()["id"].(string)
	cruzado := func(metodo, ruta, cuerpo string) func(t *testing.T, token string) {
		return func(t *testing.T, token string) {
			antes, _ := a.leerUsuario(t, id)
			if r := a.llamar(t, metodo, ruta, token, cuerpo, "If-Match", `"1"`); r.Code != http.StatusNotFound {
				t.Fatalf("token de B sobre %s: %d, se esperaba 404", ruta, r.Code)
			}
			if despues, _ := a.leerUsuario(t, id); !slices.Equal(antes.roles, despues.roles) || antes.estado != despues.estado ||
				antes.version != despues.version {
				t.Fatalf("el tenant B modificó el usuario de A: %+v → %+v", antes, despues)
			}
		}
	}
	cambio := `{"nombres":"X","apellidos":"Y","roles":["cajero"],"establecimientos":{"todos":true,"ids":[]}}`
	casos := []struct {
		metodo, ruta string
		cruzado      func(t *testing.T, token string)
	}{
		{http.MethodPost, "/usuarios", nil},
		{http.MethodPut, "/usuarios/" + id, cruzado(http.MethodPut, "/usuarios/"+id, cambio)},
		{http.MethodPost, "/usuarios/" + id + "/activar", nil},
		{http.MethodPost, "/usuarios/" + id + "/desactivar", cruzado(http.MethodPost, "/usuarios/"+id+"/desactivar", "")},
		{http.MethodPost, "/usuarios/" + id + "/reenviar-invitacion", cruzado(http.MethodPost, "/usuarios/"+id+"/reenviar-invitacion", "")},
		{http.MethodPost, "/usuarios/" + id + "/restablecer-mfa", cruzado(http.MethodPost, "/usuarios/"+id+"/restablecer-mfa", "")},
	}
	for _, c := range casos {
		t.Run(c.metodo+" "+c.ruta, func(t *testing.T) {
			authkit.Suite{
				IdP:           a.idp,
				Llamar:        authkit.LlamadaHTTP(a.h, c.metodo, httpapi.Prefijo+c.ruta),
				Valido:        a.idp.Usuario(tA, "empresa-owner"),
				SinPermiso:    a.idp.Usuario(tA, "vendedor"),
				TenantCruzado: c.cruzado,
			}.Ejecutar(t)
		})
	}
}
