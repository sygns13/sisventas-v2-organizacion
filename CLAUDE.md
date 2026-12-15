# CLAUDE.md — sisventas-v2/organizacion

Guía para Claude Code en este repo. Spec: [`../../.specs/03-organizacion/`](../../.specs/03-organizacion/) (requirements, design, tasks). Reglas generales y ADR: `../../.specs/README.md`, `../../.specs/adr/`. Generado desde `plataforma/templates/go-service` (01-plataforma T7).

## Qué es

Servicio Go `organizacion` de la v2, dueño de la estructura del tenant (empresa, establecimientos, tasas, módulos, preferencias, usuarios de empresa) y de los catálogos de referencia (ubigeo INEI, SUNAT catálogo 06): REST bajo `/api/organizacion` detrás de Traefik, PostgreSQL propio (database `organizacion`, RLS por tenant), eventos por outbox → NATS (stream `ORGANIZACION`). No consume eventos en esta entrega. Estado: T2 (esqueleto, esquema, RLS, catálogos); los endpoints llegan en T4–T8 y `orgctl` en T9.

## Comandos

Requisitos: Go 1.26, Docker, `task`; repos hermanos `../libs-go` (go.mod: `replace`) y `../plataforma` (`.env`, `versions.env`, stack local).

- `task build` — `go build ./...`
- `task test` — unitarias (`go test -short ./...`). **Una sola prueba:** `task test -- -run TestMigracionAlDia ./internal/catalogos` (o `go test -short -run TestRutas ./internal/adaptadores/http`).
- `task test:integracion` — todas, con PostgreSQL en Testcontainers (`test/integracion/esquema_test.go`: RLS A/B en cada tabla con `tenant_id`, privilegios de `_app` y `_plataforma`, catálogos, restricciones, migraciones que bajan y suben). Una: `go test -count=1 -run TestRLS_AislamientoEntreTenants ./test/integracion`. `task test:race` — con `-race` en contenedor.
- `task catalogos:sync` — copia `../contratos/catalogos` (CSV + `catalogos.json`) a `catalogos/` y regenera `migrations/00002_catalogos.sql`. `task catalogos:verificar` — copia contra su manifiesto, migración al día e igual a contratos (si el repo hermano está).
- `task lint` — golangci-lint en contenedor (`.golangci.yml`); `gofmt -l .`
- `task sqlc` — regenera `internal/adaptadores/pg/sqlc` desde `queries/*.sql` y `migrations/` (versionar el resultado).
- `task -d ../plataforma up:organizacion` — infra + observabilidad + identidad, rol `organizacion_plataforma` (`db:roles-plataforma`, idempotente) y el servicio sano (`/health/ready`). `task up` (este repo) solo reconstruye el servicio sobre un stack ya levantado. Logs: `task logs`.
- `task e2e` — por `https://app.sisventas.localhost/api/organizacion`: 401 sin token en el borde, token real (VendA) llega al servicio (404 RFC 9457 mientras no haya endpoints) y catálogos cargados en la BD del stack. Requiere la semilla de usuarios (`task k6 -- semilla.js` en `../identidad`). T11 la amplía.
- `gitleaks detect` — escaneo de secretos.

## Arquitectura (hexagonal, 01-plataforma design §6)

- `cmd/organizacion/main.go`: wiring. Config `SV_*` (`config.Load`) y `SV_IDP_*` (`auth.Config`), `obs.Setup`, verificador JWT (`auth.NewVerifier`; `auth.Check` en `/health/ready`), `datos.Migrate` (rol `_owner`; primero las de plataforma de libs-go), pools `_app` (RLS) y `_relay` (outbox), conexión NATS del relay (sin consumidores: la segunda conexión, R86, vuelve cuando los haya), `httpx` + `idem`, `eventos.RunRelay`. `organizacion salud` = healthcheck (distroless, sin shell).
- `internal/dominio`: entidades y reglas puras (sin E/S). `internal/aplicacion`: casos de uso y puertos.
- `internal/adaptadores/http` (paquete `httpapi`): rutas chi, errores RFC 9457 (`problem`). Auth (02-identidad T6, ADR-019): `Opciones.Autenticacion` = `auth.HTTPMiddleware` (obligatorio; valida el JWT aunque la petición no venga por Traefik) + `RequiereEmpresa` (platform-admin y cuentas de servicio sin tenant → 403); el tenant sale del token (`tenant.From`), nunca de `X-Tenant-Id`. Permisos por endpoint: `auth.Require("recurso:accion")` con la política YAML del servicio en `auth.Config.Politica` (llegan con los endpoints, T4–T6). Pruebas: `libs-go/auth/testkit` (IdP falso + `Suite`). `pg`: puertos con `datos.InTenantTx` + sqlc + `eventos.Enqueue` en la misma tx. `nats`: consumidores (`eventos.Consume`, inbox + efecto en una tx; DLQ `sv.dlq.<durable>`). `grpc`, `graphql`: vacíos hasta que la spec los pida.
- `migrations/*.sql` (goose, embebidas; las de plataforma `outbox`/`inbox`/`idempotencia` vienen de libs-go con historial aparte): `00001_organizacion.sql` = esquema de design §2 (`citext`, `btree_gist`; RLS con `plataforma.habilitar_rls` en toda tabla con `tenant_id`, incluida `empresas` vía `tenant_id GENERATED AS (id)`; `EXCLUDE` de vigencias y predeterminada en `tasas_impuesto`; `usuario_establecimientos` con PK y FK que incluyen `tenant_id`; únicos con `lower()` como índices) y privilegios: `_app` solo lee catálogos, solo inserta en `auditoria_configuracion` y no ve `altas_empresa`; `organizacion_plataforma` (BYPASSRLS, **solo orgctl**, nunca el servicio) SELECT/INSERT/UPDATE en las tablas del tenant, `altas_empresa` y `INSERT` en `outbox`. El rol lo crea `plataforma/postgres/init/20-roles-plataforma.sh` antes de migrar (si falta, la migración falla). `00002_catalogos.sql` = **generada** por `task catalogos:sync` (no editar); una versión nueva de un catálogo va en una migración nueva. Todas tienen `Down` (reversibles en desarrollo; lo prueba `TestMigraciones_Reversibles`).
- `catalogos/`: copia versionada de `contratos/catalogos` (decisión de T2): ubigeo INEI 2022 (25/196/1 891) y SUNAT 06 (13), con `catalogos.json` (fuente, versión, filas, SHA-256). `internal/catalogos` + `cmd/catalogos`: copia, verificación y generación del SQL.
- `compose.organizacion.yaml`: fragmento incluido por `plataforma/compose.servicios.yaml` (labels de Traefik con `sv-ratelimit@file,sv-forwardauth@file`, en ese orden: `task borde:verificar` en plataforma, R143/R144; redes `sv-edge`/`sv-internal`, DSN y NATS desde `plataforma/.env`, `SV_IDP_ISSUER` público y `SV_IDP_JWKS_URL` interno).
- `Dockerfile`: multi-stage → distroless `nonroot`; libs-go entra como contexto adicional (`--build-context libs-go=../libs-go`).

## Reglas de oro

- No modificar nada fuera de `sisventas-v2/`. El legado (`Angular-Frontend`, `Java-Backend`, `bd`) es solo lectura.
- Sin secretos en git: `.env`, certificados y llaves en `.gitignore`; `gitleaks detect` limpio. No copiar secretos del legado.
- E/S no bloqueante, deadlines y cancelación (ADR-007): todo recibe `ctx` y lo respeta. Multiempresa: tenant del token + RLS (ADR-005); nunca filtrar por un tenant del cuerpo.
- Efectos entre servicios solo por outbox → NATS; consumidores idempotentes (ADR-015).
- Si una decisión no está en la spec o en una ADR aceptada: detenerse y preguntar.
- Rama principal `master`. Una tarea de `tasks.md` = una rama `tarea/<spec>-<Tn>` = un PR. Commits convencionales. Sin merge sin revisión del usuario.
- Al terminar una tarea: marcar la casilla en `.specs/<spec>/tasks.md`, actualizar `trazabilidad.md`/`preguntas.md` si corresponde y este archivo si cambian comandos o convenciones.
