FROM golang:1.25-alpine@sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/hgweb ./cmd/hgweb

FROM builder AS tests
RUN CGO_ENABLED=0 go test -c -o /out/media.test ./internal/media

FROM mwader/static-ffmpeg:7.1.1@sha256:11a44711684c0b9f754c047dcd64235b8b52deab251bd0e0a86f22faa160749c AS media
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016 AS runtime
COPY --from=media /ffmpeg /ffprobe /usr/local/bin/
COPY --from=builder /out/hgweb /usr/local/bin/
COPY scripts/*.py scripts/*.sh /tools/
ENV PYTHONDONTWRITEBYTECODE=1
WORKDIR /tmp
RUN mkdir -p /app/data /app/cache && chown 10001:10001 /app/data /app/cache
USER 10001:10001
CMD ["hgweb", "check", "--help"]


FROM runtime AS verification
COPY --from=tests /out/media.test /usr/local/bin/
ENV HGWEB_MEDIA_TEST=1
CMD ["sh", "-ec", "sh /tools/phase0-smoke.sh && sh /tools/portrait.sh"]
FROM runtime AS release
