# Opcional: el camino principal es binario + systemd (docs/deploy.md).
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY server ./server
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/smsgate ./server/cmd/smsgate && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/smsgate /smsgate
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV SMSGATE_DB=/data/smsgate.db SMSGATE_LISTEN=0.0.0.0:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/smsgate"]
CMD ["serve"]
