# sisventas-v2 · organizacion

Servicio Go dueño de la estructura del tenant (spec `03-organizacion`): empresa, establecimientos, tasas de
impuesto, módulos, preferencias, usuarios de empresa y catálogos de referencia (ubigeo INEI 2022, SUNAT catálogo 06).
Más adelante, CLI `orgctl` para el alta de empresas (T9). Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:organizacion   # infra + identidad + rol organizacion_plataforma + servicio
task test                               # unitarias
task test:integracion                   # esquema, RLS, privilegios y catálogos (Testcontainers)
task e2e                                # borde (401), token real → servicio, catálogos cargados
task catalogos:sync                     # copia ../contratos/catalogos y regenera la migración de datos
```

API: `https://app.sisventas.localhost/api/organizacion` (contrato en `contratos/openapi/organizacion.v1.yaml`, T3).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
