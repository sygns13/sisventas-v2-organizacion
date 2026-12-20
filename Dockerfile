# syntax=docker/dockerfile:1
# Imagen de organizacion (design §6): multi-stage → distroless estática, usuario no root.
# Contexto: este repo. libs-go llega como contexto adicional (go.mod: replace => ../libs-go):
#   docker build --build-context libs-go=../libs-go .
# Las imágenes base se fijan en plataforma/versions.env (SV_IMG_GO, SV_IMG_DISTROLESS).
ARG SV_IMG_GO
ARG SV_IMG_DISTROLESS

FROM ${SV_IMG_GO} AS build
ENV CGO_ENABLED=0 GOFLAGS=-buildvcs=false
WORKDIR /src/organizacion
COPY --from=libs-go go.mod go.sum /src/libs-go/
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY --from=libs-go . /src/libs-go/
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/organizacion ./cmd/orgctl

FROM ${SV_IMG_DISTROLESS}
COPY --from=build /out/organizacion /organizacion
# orgctl: usuarios reconciliar (T7, docker compose exec organizacion /orgctl …) y empresa crear (T9, servicio orgctl del compose)
COPY --from=build /out/orgctl /orgctl
USER 65532:65532
# 8080 HTTP (Traefik); 9090 gRPC interno (solo sv-internal, sin publicar)
EXPOSE 8080 9090
ENTRYPOINT ["/organizacion"]
