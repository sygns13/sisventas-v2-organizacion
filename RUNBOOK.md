# Runbook — organizacion

Operación del servicio `organizacion` y de `orgctl` (03-organizacion T11). Spec: `.specs/03-organizacion/` (design §6
operación, §3.2 gRPC, §6.4 reconciliación). Comandos en PowerShell (Windows) o bash (Linux/CI), desde la raíz de este
repo, salvo que se diga otra cosa. URLs locales: API `https://app.sisventas.localhost/api/organizacion`, IdP
`https://auth.sisventas.localhost`, Mailpit `https://mail.sisventas.localhost`, Grafana `https://grafana.sisventas.localhost`.
Contenedor del servicio: `sisventas-v2-organizacion-1`.

Convenciones:
- **Códigos de salida:** `task` devuelve 201 cuando falla un comando. Para ver el código real de `orgctl` (tablas de §2–§4)
  en un script, usar `task -x …` (p. ej. `task -x orgctl -- empresa crear …`, `task -x snapshots`).
- **Logs:** `task logs` los sigue (`docker logs -f`; salir con Ctrl+C). Para revisar sin seguir:
  `docker logs --since 5m sisventas-v2-organizacion-1`.
- **`<uuid>` de un tenant** (= `empresas.id`): `task -d ../plataforma db:psql SVC=organizacion ROL=plataforma -- -c "select id, ruc, razon_social, estado from empresas order by razon_social"`.
- **e2e por nombre:** `TestE2E` (borde y catálogos), `TestE2E_Flujo` (empresa → establecimiento → usuario → GraphQL; la
  que corre la CI), `TestE2E_InvitacionUsuario`, `TestE2E_OrgctlEmpresaCrear`, `TestE2E_OrgctlSnapshots`:
  `task e2e -- -run 'TestE2E_Flujo$'`. Las de `orgctl` aprueban el *device grant* solas (platform-admin de la semilla).

## 1. Levantar el servicio desde cero

Requisitos: Docker, `task` (go-task), `mkcert`, `git`, PowerShell 5.1+ o pwsh, Go 1.26 (para `task build/test/e2e`).

1. Repos hermanos en una misma carpeta (compose y Taskfiles usan rutas `../`):

   ```powershell
   mkdir sisventas-v2; cd sisventas-v2
   foreach ($r in 'plataforma','libs-go','identidad','ping','catalogo','organizacion') {
     git clone "https://github.com/sygns13/sisventas-v2-$r.git" $r
   }
   ```

   `ping` y `catalogo` solo hacen falta porque `plataforma/compose.servicios.yaml` incluye sus fragmentos. `contratos` solo para
   `task contratos:sync`/`catalogos:sync`.
2. `task -d ../plataforma setup` (una vez): `.env` con contraseñas y secretos al azar (incluido
   `SV_IDP_CLIENT_ORGANIZACION_SECRET` y `SV_PG_ORGANIZACION_PLATAFORMA_PASSWORD`) y el certificado mkcert. Nada va a git.
   En Linux/CI basta `task -d ../plataforma env` y `task -d ../plataforma certs`.
3. En una máquina nueva, primero `task -d ../plataforma up` (infra + observabilidad: crea las redes `sv-edge` y
   `sv-internal`; sin ellas `up:identidad` falla con `network sv-internal declared as external`, R256). Luego
   `task -d ../plataforma up:organizacion`: infra, observabilidad, identidad (realm importado, `authz`), rol
   `organizacion_plataforma` y el servicio (espera `/health/ready`). Después de cambiar código: `task up` (solo
   reconstruye el servicio).
4. Semilla sintética para las e2e (empresas A y B, idempotente): `task -d ../identidad k6 -- semilla.js`.
5. Verificar: `docker ps` muestra `sisventas-v2-organizacion-1 (healthy)`; `task e2e -- -run 'TestE2E$|TestE2E_Flujo$'`
   pasa (borde + flujo funcional completo).

| Síntoma | Causa / solución |
|---|---|
| `falta plataforma/.env` | `task -d ../plataforma setup` (o `env`) |
| `network sv-internal declared as external, but could not be found` | Máquina nueva: `task -d ../plataforma up` y repetir (§1.3) |
| Linux: 404 o `tls: unrecognized name` por Traefik; en sus logs `permission denied` (socket de Docker o `/certs/*-key.pem`) | Traefik corre como uid 65532 (pensado para Docker Desktop): `sudo setfacl -m u:65532:rw /var/run/docker.sock` y `sudo setfacl -m u:65532:r ../plataforma/certs/*-key.pem`, luego `task -d ../plataforma up` (R257; así lo hace la CI) |
| La migración falla con `role "organizacion_plataforma" does not exist` | `task -d ../plataforma db:roles-plataforma` (volumen creado antes de T9) |
| El servicio no queda *healthy* | `/health/ready` exige BD, NATS y el JWKS del IdP: `task logs`; si el realm no está, `task -d ../identidad import` |
| 503 `ErrIdentidad` en `/usuarios*` o en configuración | Admin API de Keycloak caída o secreto de `svc-organizacion` distinto del realm (§5). Métrica `organizacion_idp_errores_total` (§6) |
| `conectar como organizacion_*` en las e2e | Puertos de PostgreSQL no publicados: `SV_PUBLICAR_PUERTOS=1` en `../plataforma/.env` |
| `ruc`/`legacy_id` duplicado al recargar la migración | `task -d ../migracion-datos organizacion:vaciar` (R251) |

Base de datos (rol con RLS forzada, por tenant): `task -d ../plataforma db:psql SVC=organizacion` (`ROL=app` por
defecto; `ROL=plataforma` ve todos los tenants, **solo lectura para diagnóstico**; no escribir a mano).

## 2. Alta de una empresa (`orgctl empresa crear`, H-ORG-02)

Requiere el servicio levantado (`task up`, por la imagen) y un usuario **platform-admin** con TOTP.

```powershell
task orgctl -- empresa crear --ruc 20123456789 --razon-social "Mi Empresa S.A.C." --direccion "Av. Uno 123" `
  --ubigeo 150101 --dueno-email dueno@miempresa.pe --dueno-nombres Ana --dueno-apellidos Pérez `
  [--nombre-comercial "Mi Empresa"] [--telefono "01-1234567"] [--email contacto@miempresa.pe]
```

1. Valida los datos **antes** de pedir sesión (RUC con dígito verificador, ubigeo del catálogo INEI): si algo falla,
   sale con 3 y lista los campos.
2. Muestra la URL del *device grant* y un código: abrirla en el navegador, iniciar sesión como platform-admin (TOTP) y
   aprobar. Un usuario sin `platform-admin` → salida 1.
3. Avanza los pasos de `altas_empresa`: `DATOS` (empresa, establecimiento `0000`, IGV 18 % desde hoy, módulos,
   preferencias, eventos) → `ORG_IDP` (organización con alias = tenant) → `GRUPOS` (`rol-*`) → `DUENO_IDP` →
   `INVITACION` → `COMPLETA`. Imprime `tenant_id`, organización y dueño.

| Salida | Significado | Qué hacer |
|---|---|---|
| 0 | Alta completa, o "ya estaba dada de alta (sin cambios)" | Nada. El dueño recibe la invitación (contraseña + TOTP) |
| 1 | Error (IdP, BD, red, sesión) | Repetir **el mismo comando**: reanuda desde el último paso sin duplicar. Si dice "ya existe una empresa con ese RUC fuera de orgctl" (empresa migrada) o "hay un alta en curso de ese RUC con otro dueño", no reintentar: revisar los datos |
| 2 | Otra ejecución tiene el RUC (*advisory lock*) | Esperar a que termine y repetir |
| 3 | Datos inválidos | Corregir los flags indicados |

Casos especiales: si el dueño ya tenía cuenta (R58), se agrega a la empresa sin invitación y se le avisa por correo; si
ya existía una organización con ese RUC en el IdP (`task empresa:agregar` de identidad, R159), se reutiliza. Estado de
un alta: `task -d ../plataforma db:psql SVC=organizacion ROL=plataforma -- -c "select ruc, paso, estado, actualizado_en from altas_empresa order by actualizado_en desc limit 5"`.

## 3. Reconciliación con el IdP (design §6.4)

Corre sola cada `SV_RECONCILIAR_CADA` (por defecto `15m`) en una réplica a la vez (*advisory lock*). Corrige roles,
estado (deshabilitado en el IdP → `INACTIVO`; invitación completada → `ACTIVO`) y email; cierra altas de usuario
`PENDIENTE_IDP` de más de 15 min (→ `FALLIDO`). Auditoría con acción `RECONCILIAR` y actor `svc-organizacion`.

A mano (pide sesión platform-admin, igual que §2):

```powershell
task reconciliar                       # todos los tenants
task reconciliar -- -tenant <uuid>     # uno o varios (-tenant repetible)
```

Salida 0 (imprime corregidos y "sin resolver"), 1 error, 2 otra réplica está reconciliando (esperar y repetir).

"Sin resolver" no se corrige solo; revisar en la consola del IdP (`<kc>/admin/`, organización con alias = tenant):

| Tipo | Qué hacer |
|---|---|
| `organizacion_inexistente` | El tenant no tiene organización: repetir el alta (§2) |
| `miembro_sin_perfil` | Miembro de la organización sin fila en `usuarios_empresa`: darlo de alta por la API o quitarlo de la organización |
| `perfil_sin_miembro` | Usuario de la empresa que no es miembro: volver a agregarlo en el IdP o desactivarlo por la API |
| `rol_desconocido` | Grupo `rol-*` que no es un rol de empresa: borrarlo del IdP |
| `inactivo_con_roles` | Usuario `INACTIVO` con grupos `rol-*`: quitarle los grupos o activarlo por la API |
| `email_duplicado` | El email del IdP ya lo usa otro usuario de la empresa: corregir uno de los dos |
| `sin_owner` | Ningún `empresa-owner` activo (ORG-R5): asignar uno por la API o en el IdP |
| `error` | Falló el IdP o la BD en ese tenant: ver `task logs` y repetir |

Métricas (§6): `organizacion_reconciliacion_diferencias_total{tipo,resultado}` y
`organizacion_reconciliacion_duracion_seconds_{bucket,count,sum}`.

## 4. Snapshots (`OrganizacionSnapshot`, ADR-015 §7)

Un `OrganizacionSnapshot` lleva el estado completo de un tenant (empresa, establecimientos, tasas, módulos,
preferencias, usuarios) y lo usan los consumidores para reconstruir su réplica. Normalmente lo piden ellos por gRPC
`SolicitarSnapshots` (`organizacion:9090`, solo `sv-internal`, cuentas `svc-migracion` y `svc-facturacion`): por ejemplo
`migracion-datos` al final de `task organizacion`.

A mano, después de un incidente con un consumidor o tras reparar datos (pide sesión platform-admin, R255):

```powershell
task snapshots -- -tenant <uuid>       # uno o varios
task snapshots                         # todos los tenants (incluidas las empresas SUSPENDIDA)
```

Salidas: 0 `snapshots encolados: N`; 1 error (repetir es seguro: los consumidores son idempotentes); 3 si un tenant no
existe (no encola ninguno). No hay salida 2 (no toma bloqueos). Los eventos van al outbox en la misma transacción que la
lectura y el relay los publica en el stream `ORGANIZACION`. Comprobar que salieron (`pendientes` = 0 al cabo de unos
segundos):

```powershell
task -d ../plataforma db:psql SVC=organizacion ROL=owner -- -c "select set_config('app.tenant_id','<uuid>',false); select count(*) filter (where publicado_en is null) as pendientes, count(*) as total from outbox"
```

## 5. Rotar el secreto de `svc-organizacion`

`svc-organizacion` usa la Admin API de Keycloak (client_credentials). El secreto vive solo en `../plataforma/.env`
(`SV_IDP_CLIENT_ORGANIZACION_SECRET`; en producción, el `.env` o secreto del despliegue) y el realm lo toma de ahí
(`identidad/realm/sisventas.yaml`: `secret: $(env:…)`). No hay solape entre el secreto viejo y el nuevo (R254): durante
unos segundos, entre la importación y el reinicio, las llamadas a la Admin API fallan con 503 reintentable (alta y cambios
de usuarios, `PUT /modulos`/`/preferencias` cuando tocan el IdP, un ciclo del reconciliador). El login y la validación
de JWT de los usuarios no se ven afectados. Hacerlo fuera del horario de atención.

1. Generar un secreto nuevo: borrar la línea `SV_IDP_CLIENT_ORGANIZACION_SECRET=` de `../plataforma/.env` y correr
   `task -d ../plataforma env` (agrega solo las variables que faltan, con un valor al azar; no toca las demás; deja
   además un comentario `# Agregadas por generar-env.ps1`, inofensivo). Borrar la línea:
   - bash: `sed -i '/^SV_IDP_CLIENT_ORGANIZACION_SECRET=/d' ../plataforma/.env`
   - PowerShell (sin BOM): `$f = Resolve-Path ../plataforma/.env; [IO.File]::WriteAllLines($f, (Get-Content $f | Where-Object { $_ -notmatch '^SV_IDP_CLIENT_ORGANIZACION_SECRET=' }))`
2. Aplicarlo en el IdP: `task -d ../identidad import` (keycloak-config-cli + FGAP; idempotente). Desde aquí el secreto
   viejo deja de servir. El aviso `Found orphan containers (…organizacion-1 …ping-1)` es normal: **no** usar
   `--remove-orphans` (borraría los servicios).
3. Inmediatamente, recrear el servicio con el valor nuevo: `task up`. `orgctl` (job del compose) lee `.env` en cada
   ejecución: no requiere nada.
4. Verificar: `docker ps` muestra el servicio *healthy*, `docker logs --since 5m sisventas-v2-organizacion-1` sin
   errores `idp.*`, y una operación que use la
   Admin API (p. ej. `task e2e -- -run TestE2E_InvitacionUsuario` en local, o `task reconciliar` en producción) termina
   bien.

Si el secreto se filtró: hacer lo mismo de inmediato y revisar en la consola del IdP (eventos de administración) qué
hizo `service-account-svc-organizacion` desde la fecha probable de la filtración.

## 6. Diagnóstico rápido

- Logs: `task logs` (JSON; `trace_id` para buscar la traza en Grafana → Tempo). Sin emails en los logs del reconciliador.
- Salud: `docker inspect --format '{{.State.Health.Status}}' sisventas-v2-organizacion-1`; el healthcheck es
  `/organizacion salud` (imagen distroless, sin shell: usar `docker exec … /orgctl …` o `/organizacion …`, no `sh`).
- Métricas: Grafana (`https://grafana.sisventas.localhost`) → Explore → datasource Prometheus. Clave:
  `organizacion_idp_errores_total` (IdP; la serie no existe hasta el primer error = 0),
  `organizacion_reconciliacion_diferencias_total`, `organizacion_reconciliacion_duracion_seconds_*` y las HTTP/gRPC de otel.
- GraphQL (subgrafo, sin ruta en Traefik hasta 13 T3): `POST http://organizacion:8080/graphql` desde `sv-internal`
  con un token de usuario (así lo lee `TestE2E_Flujo`).
