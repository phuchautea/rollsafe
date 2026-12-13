FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=0.2.0
RUN CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=${VERSION}" -o /out/rollsafe ./cmd/rollsafe

# Keep git available in the runtime image so rollsafe can read --base snapshots via git cat-file.
FROM alpine/git:latest
COPY --from=builder /out/rollsafe /usr/local/bin/rollsafe
ENTRYPOINT ["rollsafe"]
