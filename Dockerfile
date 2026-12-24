# continuum — cgo 없는 정적 바이너리 (PRD §12.6). 타깃: controller(기본) · agent
FROM golang:1.26@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN mkdir -p /out/data && CGO_ENABLED=0 go build -o /out/controller ./cmd/controller \
 && CGO_ENABLED=0 go build -o /out/continuum-agent ./cmd/agent \
 && CGO_ENABLED=0 go build -o /out/continuum ./cmd/continuum

# Agent (FR-N04/N08): docker run … continuum-agent run --controller https://controller:8443 --token <CTM1…> --root /disks/d1
FROM gcr.io/distroless/static-debian12:latest@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2 AS agent
COPY --from=build /out/continuum-agent /continuum-agent
ENV CONTINUUM_AGENT_DIR=/state
VOLUME ["/state"]
ENTRYPOINT ["/continuum-agent"]
CMD ["run"]

# Web UI (apps/web) built once and served by the Controller from /web (same origin, no separate web server)
FROM node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e AS web
WORKDIR /src
RUN corepack enable && corepack prepare pnpm@11.10.0 --activate
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/web/package.json apps/web/
COPY apps/desktop/package.json apps/desktop/
COPY apps/extension/package.json apps/extension/
RUN pnpm install --frozen-lockfile --filter @continuum/web...
COPY apps/web apps/web
RUN pnpm --filter @continuum/web build

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS controller
COPY --from=build /out/controller /controller
COPY --from=build /out/continuum /continuum
COPY --from=web /src/apps/web/dist /web
COPY --from=build --chown=65532:65532 /out/data /data
ENV CONTINUUM_WEB_DIR=/web
USER 65532:65532
EXPOSE 8080 8443
CMD ["/controller"]
