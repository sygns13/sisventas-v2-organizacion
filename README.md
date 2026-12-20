# sisventas-v2 · organizacion

Servicio Go dueño de la estructura del tenant (spec `03-organizacion`): empresa, establecimientos, tasas de
impuesto, módulos, preferencias, usuarios de empresa (con Keycloak) y catálogos de referencia (ubigeo INEI 2022, SUNAT
catálogo 06). REST de comandos, subgrafo GraphQL de lectura, gRPC interno (estado y *snapshots*), eventos por outbox →
NATS y la CLI `orgctl` (alta de empresas, reconciliación con el IdP, *snapshots*). Generado desde
`plataforma/templates/go-service`.

```
task -d ../plataforma up:organizacion   # infra + identidad + rol organizacion_plataforma + servicio
task up                                 # reconstruye solo el servicio
task test                               # unitarias
task test:integracion                   # integración (Testcontainers: PostgreSQL, Keycloak, Mailpit)
task e2e                                # contra el stack (requiere la semilla: task -d ../identidad k6 -- semilla.js)
task orgctl -- empresa crear …          # alta de empresa (sesión platform-admin)
task reconciliar | task snapshots       # operación dentro del contenedor (sesión platform-admin)
```

- API: `https://app.sisventas.localhost/api/organizacion` (contrato en `../contratos/openapi/organizacion.v1.yaml`).
- Operación (levantar desde cero, alta, reconciliación, *snapshots*, rotación del secreto): [RUNBOOK.md](RUNBOOK.md).
- Desarrollo (arquitectura, convenciones, todos los comandos): [CLAUDE.md](CLAUDE.md).
- CI: lint, `-race` con integración, govulncheck, imagen + Trivy y gitleaks en cada PR; la e2e con el compose completo
  solo en `master` (o a mano con *Run workflow*).
