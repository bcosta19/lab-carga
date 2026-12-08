# syntax=docker/dockerfile:1

# Imagem do lab-carga. O painel (Vue) é compilado com bun, o binário Go embute o
# resultado e a imagem final leva o cliente docker: o laboratório sobe containers
# (compose dos projetos e k6) pelo socket do host.

ARG BUN_IMAGEM=oven/bun:1
ARG GO_IMAGEM=golang:1.25-alpine
ARG DOCKER_IMAGEM=docker:29-cli

FROM ${BUN_IMAGEM} AS painel
WORKDIR /src/web
# Dependências antes do código: a camada do bun fica em cache enquanto o lockfile não muda.
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
# O diagnóstico do relatório inclui o provider de métricas por rota (import ?raw).
COPY runtime/k6/LabCargaServiceProvider.php /src/runtime/k6/
RUN bun run build

FROM ${GO_IMAGEM} AS binario
ARG VERSAO=desconhecida
ARG COMMIT=desconhecido
ARG DATA=desconhecida
WORKDIR /src
COPY . .
# O dist do painel vem do estágio anterior; web/dist não entra no contexto (.dockerignore).
COPY --from=painel /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false \
    -ldflags "-s -w \
      -X github.com/bcosta19/lab-carga/internal/version.Version=${VERSAO} \
      -X github.com/bcosta19/lab-carga/internal/version.Commit=${COMMIT} \
      -X github.com/bcosta19/lab-carga/internal/version.Date=${DATA}" \
    -o /out/lab-carga ./cmd/lab-carga

FROM ${DOCKER_IMAGEM}
ARG VERSAO=desconhecida
LABEL org.opencontainers.image.source="https://github.com/bcosta19/lab-carga" \
      org.opencontainers.image.version="${VERSAO}"
# curl só serve ao healthcheck; git e ssh são usados pelo laboratório para baixar repositórios.
RUN apk add --no-cache ca-certificates curl git openssh-client tzdata
COPY --from=binario /out/lab-carga /usr/local/bin/lab-carga
# A raiz é montada no mesmo caminho do host (compose): os binds dos containers
# de teste são resolvidos pelo daemon do host, então o caminho precisa bater.
ENV LAB_RAIZ=/srv/lab-carga
WORKDIR /srv/lab-carga
EXPOSE 8090
ENTRYPOINT ["lab-carga"]
CMD ["painel", "-endereco", ":8090"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD ["curl", "-fsS", "-o", "/dev/null", "http://127.0.0.1:8090/api/saude"]
