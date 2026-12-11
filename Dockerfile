# Serviço WhatsApp do Floume (motor whatsmeow, Go). Binário estático, sem CGO e sem Chrome.
FROM golang:1.27-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY whatsmeow/go.mod whatsmeow/go.sum ./
RUN go mod download
COPY whatsmeow/ ./
RUN go build -trimpath -ldflags "-s -w" -o /out/wwebjs-whatsmeow ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/wwebjs-whatsmeow /app/wwebjs-whatsmeow
# whatsmeow.db (credenciais e histórico) fica em SESSIONS_PATH: monte um volume aqui.
ENV SESSIONS_PATH=/app/sessions PORT=3000
VOLUME ["/app/sessions"]
EXPOSE 3000
ENTRYPOINT ["/app/wwebjs-whatsmeow"]
