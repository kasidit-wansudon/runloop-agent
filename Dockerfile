FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/runloop ./cmd/runloop \
    && mkdir /out/data /out/workspace /out/agents

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /out/ /
USER 65532:65532
ENV ADDR=0.0.0.0:8080 AGENTS_DIR=/agents DATA_DIR=/data WORKSPACE=/workspace LOG_FORMAT=json
EXPOSE 8080
ENTRYPOINT ["/runloop"]
CMD ["serve"]
