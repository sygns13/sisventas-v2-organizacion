# sisventas-v2 · organizacion

Servicio Go de la v2 de Sistema de Ventas, generado desde `plataforma/templates/go-service`.

```
task up      # (antes: task up en ../plataforma)
task test    # unitarias
task e2e     # Traefik → servicio → outbox → NATS → consumidor + traza en Tempo
```

API: `https://app.sisventas.localhost/api/organizacion` (contrato en `contratos/openapi/organizacion.v1.yaml`).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
