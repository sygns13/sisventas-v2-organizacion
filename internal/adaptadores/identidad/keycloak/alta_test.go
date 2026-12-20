package keycloak

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

func TestOrganizacionPorRUC(t *testing.T) {
	orgs := []map[string]any{
		{"id": "o1", "alias": "a1", "name": "Uno", "attributes": map[string][]string{"ruc": {"20131312955"}}},
		{"id": "o2", "alias": "a2", "name": "Dos", "attributes": map[string][]string{"ruc": {"2013131295"}}}, // q parcial
	}
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if ruta(r) == "GET /organizations" {
			return jsonW(w, 200, orgs)
		}
		return false
	})
	o, err := c.OrganizacionPorRUC(t.Context(), "20131312955")
	if err != nil || o.ID != "o1" || o.Alias != "a1" || o.RUC != "20131312955" || o.Nombre != "Uno" {
		t.Fatalf("o = %+v, err = %v", o, err)
	}
	if !strings.Contains(k.pedidas[0], "q=ruc%3A20131312955") || !strings.Contains(k.pedidas[0], "briefRepresentation=false") {
		t.Fatalf("petición = %s", k.pedidas[0])
	}
	if _, err := c.OrganizacionPorRUC(t.Context(), "20100047218"); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("sin coincidencia: %v", err)
	}
	orgs = append(orgs, map[string]any{"id": "o3", "alias": "a3", "attributes": map[string][]string{"ruc": {"20131312955"}}})
	if _, err := c.OrganizacionPorRUC(t.Context(), "20131312955"); !errors.Is(err, aplicacion.ErrOrganizacionAjena) {
		t.Fatalf("dos con el ruc: %v", err)
	}
}

func TestOrganizacionPorAlias(t *testing.T) {
	tid := uuid.New()
	_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch ruta(r) {
		case "GET /organizations":
			return jsonW(w, 200, []map[string]any{{"id": "o1", "alias": tid.String()}})
		case "GET /organizations/o1":
			return jsonW(w, 200, map[string]any{"id": "o1", "alias": tid.String(), "name": "Uno",
				"attributes": map[string][]string{"ruc": {"20131312955"}}})
		}
		return false
	})
	o, err := c.OrganizacionPorAlias(t.Context(), tid.String())
	if err != nil || o.ID != "o1" || o.RUC != "20131312955" {
		t.Fatalf("o = %+v, err = %v", o, err)
	}
	if _, err := c.OrganizacionPorAlias(t.Context(), uuid.NewString()); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("otro alias: %v", err)
	}
	if _, err := c.OrganizacionPorAlias(t.Context(), "no-uuid"); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("alias no UUID: %v", err)
	}
}

func TestCrearOrganizacion(t *testing.T) {
	tid := uuid.New()
	nueva := aplicacion.OrganizacionIdP{Alias: tid.String(), Nombre: "Uno S.A.C.", RUC: "20131312955"}
	t.Run("creada", func(t *testing.T) {
		k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
			if ruta(r) == "POST /organizations" {
				w.Header().Set("Location", "http://kc/admin/realms/sisventas/organizations/o9")
				w.WriteHeader(http.StatusCreated)
				return true
			}
			return false
		})
		id, err := c.CrearOrganizacion(t.Context(), nueva, true)
		if err != nil || id != "o9" {
			t.Fatalf("id = %q, err = %v", id, err)
		}
		cuerpo := k.cuerpos["POST /organizations"]
		for _, s := range []string{`"alias":"` + tid.String() + `"`, `"name":"Uno S.A.C."`, `"ruc":["20131312955"]`,
			`"mfa_obligatorio_admins":["true"]`, `"enabled":true`} {
			if !strings.Contains(cuerpo, s) {
				t.Fatalf("cuerpo sin %s: %s", s, cuerpo)
			}
		}
		// El alias queda en caché: OrganizacionPorAlias no pagina.
		if _, err := c.organizacion(t.Context(), tid); err != nil || k.llamadas("GET /organizations?") != 0 {
			t.Fatalf("caché: %v", err)
		}
	})
	t.Run("409 de la misma organización (respuesta perdida)", func(t *testing.T) {
		k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
			switch ruta(r) {
			case "POST /organizations":
				return jsonW(w, 409, map[string]string{"errorMessage": "conflict"})
			case "GET /organizations":
				return jsonW(w, 200, []map[string]any{{"id": "o1", "alias": tid.String()}})
			case "GET /organizations/o1":
				return jsonW(w, 200, map[string]any{"id": "o1", "alias": tid.String(), "attributes": map[string][]string{"ruc": {"20131312955"}}})
			}
			return false
		})
		if id, err := c.CrearOrganizacion(t.Context(), nueva, true); err != nil || id != "o1" {
			t.Fatalf("id = %q, err = %v", id, err)
		}
		if k.llamadas("POST /organizations") != 1 {
			t.Fatal("no se reintenta un POST")
		}
	})
	t.Run("409 de otra organización (nombre en uso)", func(t *testing.T) {
		_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
			switch ruta(r) {
			case "POST /organizations":
				return jsonW(w, 409, map[string]string{"errorMessage": "conflict"})
			case "GET /organizations":
				return jsonW(w, 200, []map[string]any{})
			}
			return false
		})
		if _, err := c.CrearOrganizacion(t.Context(), nueva, true); !errors.Is(err, aplicacion.ErrOrganizacionAjena) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("400", func(t *testing.T) {
		_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
			return jsonW(w, 400, map[string]string{"errorMessage": "bad"})
		})
		if _, err := c.CrearOrganizacion(t.Context(), nueva, true); estadoHTTP(err) != 400 {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAsegurarGruposRol(t *testing.T) {
	tid := uuid.New()
	grupos := []map[string]string{{"id": "g-owner", "name": "rol-empresa-owner"}, {"id": "x", "name": "otro"}}
	posts := 0
	k, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch p := ruta(r); {
		case p == "GET /organizations":
			return jsonW(w, 200, []map[string]any{{"id": "o1", "alias": tid.String()}})
		case p == "GET /clients":
			return jsonW(w, 200, []map[string]string{{"id": "api-1", "clientId": "sisventas-api"}})
		case p == "GET /organizations/o1/groups":
			return jsonW(w, 200, grupos)
		case p == "POST /organizations/o1/groups":
			posts++
			if posts == 2 { // rol-cajero: otro intento lo creó → 409
				grupos = append(grupos, map[string]string{"id": "g-cajero", "name": "rol-cajero"})
				return jsonW(w, 409, map[string]string{"errorMessage": "exists"})
			}
			w.Header().Set("Location", "http://kc/x/groups/g-vendedor")
			w.WriteHeader(http.StatusCreated)
			return true
		case strings.HasPrefix(p, "GET /clients/api-1/roles/"):
			return jsonW(w, 200, map[string]string{"id": "r-" + strings.TrimPrefix(p, "GET /clients/api-1/roles/")})
		case strings.HasSuffix(p, "/role-mappings/clients/api-1"):
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		return false
	})
	if err := c.AsegurarGruposRol(t.Context(), tid, []string{"empresa-owner", "vendedor", "cajero"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(k.cuerpos["POST /organizations/o1/groups"], `"name":"rol-cajero"`) {
		t.Fatalf("último grupo pedido: %s", k.cuerpos["POST /organizations/o1/groups"])
	}
	for _, g := range []string{"g-owner", "g-vendedor", "g-cajero"} {
		if k.llamadas("POST /organizations/o1/groups/"+g+"/role-mappings/clients/api-1") != 1 {
			t.Fatalf("sin rol para %s: %v", g, k.pedidas)
		}
	}
	if k.llamadas("GET /clients?clientId=sisventas-api") != 1 {
		t.Fatal("busca el cliente una vez")
	}
	// Segunda vez: el UUID del cliente queda en caché.
	if err := c.AsegurarGruposRol(t.Context(), tid, []string{"empresa-owner"}); err != nil || k.llamadas("GET /clients?") != 1 {
		t.Fatalf("caché del cliente: %v", err)
	}
}

func TestAsegurarGruposRol_SinClienteAPI(t *testing.T) {
	_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if ruta(r) == "GET /clients" {
			return jsonW(w, 200, []map[string]string{})
		}
		return false
	})
	if err := c.AsegurarGruposRol(t.Context(), uuid.New(), []string{"vendedor"}); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("err = %v", err)
	}
}

func TestOperacionDeUsuario(t *testing.T) {
	_, c := nuevoKC(t, func(w http.ResponseWriter, r *http.Request) bool {
		if ruta(r) == "GET /users/u1" {
			return jsonW(w, 200, map[string]any{"id": "u1", "attributes": map[string][]string{"creado_por_op": {"op-7"}}})
		}
		return false
	})
	if op, err := c.OperacionDeUsuario(t.Context(), "u1"); err != nil || op != "op-7" {
		t.Fatalf("op = %q, err = %v", op, err)
	}
	if _, err := c.OperacionDeUsuario(t.Context(), "u2"); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatalf("err = %v", err)
	}
}
