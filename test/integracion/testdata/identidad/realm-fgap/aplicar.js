// Paso REST idempotente posterior a keycloak-config-cli (design §2, R49): permisos FGAP v2 de las cuentas de servicio que
// usan la Admin API. config-cli no puede aplicarlos (403 sobre admin-permissions, spike c).
// Estado deseado (R47, R147; base: spike b-fgap.js modo "todos" y a2-svc-grupos.js):
//   - políticas de cliente: pol-svc-admin-api (svc-organizacion y svc-migracion) y pol-svc-migracion (solo svc-migracion);
//   - perm-svc-usuarios: Users de tipo completo (view, manage, map-roles, reset-password, manage-group-membership);
//   - perm-svc-organizaciones: Organizations de tipo completo (view, manage; incluye grupos rol-* y sus miembros);
//   - perm-svc-roles-empresa: map-role SOLO sobre los roles de sisventas-api (resueltos por nombre: UUIDs del servidor);
//     los tres con pol-svc-admin-api;
//   - perm-svc-rol-plataforma: map-role sobre platform-admin SOLO con pol-svc-migracion (usuarios legado tipo 1-3, T7).
//   - perm-svc-cliente-api: view SOLO sobre el cliente sisventas-api, con pol-svc-migracion (T7 resuelve su UUID y sus
//     roles para los grupos rol-*). Si Organización (03) lo necesita, pasa a pol-svc-admin-api (no un permiso aparte).
// IMPORTANTE: KC evalúa juntos todos los permisos que aplican a un recurso y solo admite UNANIMOUS. Un permiso por cuenta
// sobre el mismo tipo de recurso le niega a la otra cuenta lo que la primera permite: por eso una cuenta nueva se agrega
// a la política compartida (pol-svc-admin-api), no con permisos propios (R147).
// svc-organizacion: sin escalada (no asigna platform-admin ni roles de realm-management, ni lee estos permisos). KC 26.8
// no restringe por organización: Organización (03) valida el tenant antes de cada llamada (R47).
// svc-migracion: el cliente está habilitado solo en local (SV_IDP_MIGRACION_HABILITADO); deshabilitado no obtiene tokens.
// Idempotente: crea lo que falta, corrige lo que difiere y borra los perm-svc-* y pol-svc-* que ya no se declaran; si
// todo coincide, no escribe nada.
// Lo ejecuta `task identidad:import` (plataforma) con la imagen de k6: docker compose run --rm --no-deps kc-fgap
import http from 'k6/http';
import exec from 'k6/execution';

export const options = { iterations: 1, vus: 1 };

const KC = __ENV.KC_ADMIN_URL || 'http://keycloak:8080';
const R = `${KC}/admin/realms/sisventas`;
// política → clientes
const POLITICAS = { 'pol-svc-admin-api': ['svc-organizacion', 'svc-migracion'], 'pol-svc-migracion': ['svc-migracion'] };
const PREFIJO_PERM = 'perm-svc-';
const PREFIJO_POL = 'pol-svc-';

function adminToken() {
  const r = http.post(`${KC}/realms/master/protocol/openid-connect/token`, {
    grant_type: 'password', client_id: 'admin-cli',
    username: __ENV.SV_IDP_ADMIN_USER, password: __ENV.SV_IDP_ADMIN_PASSWORD,
  });
  if (r.status !== 200) exec.test.abort(`FGAP: token de admin ${r.status}`);
  return r.json('access_token');
}

let H;
function get(p) {
  const r = http.get(`${R}${p}`, H);
  if (r.status !== 200) exec.test.abort(`FGAP: GET ${p} ${r.status}`);
  return r.json();
}
function uno(p, que) {
  const l = get(p);
  if (!Array.isArray(l) || l.length !== 1) exec.test.abort(`FGAP: falta ${que}`);
  return l[0];
}
function escribir(metodo, p, cuerpo, esperados) {
  const r = http.request(metodo, `${R}${p}`, cuerpo === null ? null : JSON.stringify(cuerpo), H);
  if (!esperados.includes(r.status)) exec.test.abort(`FGAP: ${metodo} ${p} ${r.status} ${r.body}`);
  return r;
}
const ordenado = (a) => [...a].sort().join(',');

export default function () {
  H = { headers: { Authorization: `Bearer ${adminToken()}`, 'Content-Type': 'application/json' } };
  const realm = get('');
  if (realm.adminPermissionsEnabled !== true) exec.test.abort('FGAP: adminPermissionsEnabled=false (¿se importó realm/?)');
  const ap = uno('/clients?clientId=admin-permissions', 'el cliente admin-permissions').id;
  const api = uno('/clients?clientId=sisventas-api', 'el cliente sisventas-api').id;
  const rs = `/clients/${ap}/authz/resource-server`;
  const cambios = [];

  // --- Políticas de cliente ---
  const pol = {};
  for (const nombre of Object.keys(POLITICAS)) {
    const svc = POLITICAS[nombre].map((c) => uno(`/clients?clientId=${c}`, `el cliente ${c} (¿se importó realm/?)`).id);
    let p = get(`${rs}/policy?name=${nombre}&exact=true`).find((x) => x.name === nombre);
    if (p) {
      const actual = get(`${rs}/policy/client/${p.id}`);
      if (ordenado(actual.clients || []) !== ordenado(svc) || actual.logic !== 'POSITIVE') {
        escribir('PUT', `${rs}/policy/client/${p.id}`, { id: p.id, name: nombre, clients: svc, logic: 'POSITIVE' }, [201, 204]);
        cambios.push(`${nombre}:actualizada`);
      }
    } else {
      p = escribir('POST', `${rs}/policy/client`, { name: nombre, clients: svc, logic: 'POSITIVE' }, [201]).json();
      cambios.push(`${nombre}:creada`);
    }
    pol[nombre] = p.id;
  }

  // --- Permisos deseados ---
  const rolesApi = get(`/clients/${api}/roles`).map((r) => r.id);
  if (rolesApi.length !== 6) exec.test.abort(`FGAP: sisventas-api debe tener 6 roles (tiene ${rolesApi.length})`);
  const plat = get('/roles/platform-admin').id;
  const ambas = [pol['pol-svc-admin-api']];
  const deseados = [
    { name: `${PREFIJO_PERM}usuarios`, resourceType: 'Users', resources: [], policies: ambas,
      scopes: ['view', 'manage', 'map-roles', 'reset-password', 'manage-group-membership'] },
    { name: `${PREFIJO_PERM}organizaciones`, resourceType: 'Organizations', resources: [], scopes: ['view', 'manage'], policies: ambas },
    { name: `${PREFIJO_PERM}roles-empresa`, resourceType: 'Roles', resources: rolesApi, scopes: ['map-role'], policies: ambas },
    { name: `${PREFIJO_PERM}rol-plataforma`, resourceType: 'Roles', resources: [plat], scopes: ['map-role'], policies: [pol['pol-svc-migracion']] },
    { name: `${PREFIJO_PERM}cliente-api`, resourceType: 'Clients', resources: [api], scopes: ['view'], policies: [pol['pol-svc-migracion']] },
  ];

  const existentes = get(`${rs}/permission?max=1000`).filter((p) => p.name.startsWith(PREFIJO_PERM));
  for (const d of deseados) {
    const cuerpo = {
      name: d.name, type: 'scope', logic: 'POSITIVE', decisionStrategy: 'UNANIMOUS',
      resourceType: d.resourceType, resources: d.resources, scopes: d.scopes, policies: d.policies,
    };
    const e = existentes.find((p) => p.name === d.name);
    if (!e) {
      escribir('POST', `${rs}/permission/scope`, cuerpo, [201]);
      cambios.push(`${d.name}:creado`);
      continue;
    }
    // Estado actual: recursos (UUIDs o vacío = tipo completo), scopes y políticas asociadas
    const actual = get(`${rs}/permission/scope/${e.id}`);
    const recursos = get(`${rs}/policy/${e.id}/resources`).map((x) => x.name)
      .filter((n) => n !== d.resourceType); // el recurso "tipo completo" se llama como el tipo
    const scopes = get(`${rs}/policy/${e.id}/scopes`).map((x) => x.name);
    const politicas = get(`${rs}/policy/${e.id}/associatedPolicies`).map((x) => x.id);
    const igual = actual.resourceType === d.resourceType && actual.decisionStrategy === 'UNANIMOUS' &&
      ordenado(recursos) === ordenado(d.resources) && ordenado(scopes) === ordenado(d.scopes) &&
      ordenado(politicas) === ordenado(d.policies);
    if (!igual) {
      escribir('PUT', `${rs}/permission/scope/${e.id}`, Object.assign({ id: e.id }, cuerpo), [201, 204]);
      cambios.push(`${d.name}:actualizado`);
    }
  }
  for (const e of existentes) {
    if (!deseados.some((d) => d.name === e.name)) {
      escribir('DELETE', `${rs}/permission/${e.id}`, null, [204]);
      cambios.push(`${e.name}:borrado`);
    }
  }
  // Políticas pol-svc-* que ya no se declaran
  const declaradas = Object.keys(POLITICAS);
  for (const p of get(`${rs}/policy?max=1000`).filter((x) => x.name.startsWith(PREFIJO_POL) && !declaradas.includes(x.name))) {
    escribir('DELETE', `${rs}/policy/${p.id}`, null, [204]);
    cambios.push(`${p.name}:borrada`);
  }
  console.log(`FGAP OK permisos=${deseados.length} cambios=${cambios.length ? cambios.join(' ') : 'ninguno'}`);
}
