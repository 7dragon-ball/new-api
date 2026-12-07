FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS builder

WORKDIR /build/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY ./web ./
COPY ./VERSION /build/VERSION
RUN DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION=$(cat /build/VERSION) bun run build

FROM golang:1.26.10-alpine@sha256:9ce231b28998b32e116927c61aa5c406183061d4f3f2d61b292c88e7f6bdf7ca AS builder2
ENV GO111MODULE=on CGO_ENABLED=0 GOWORK=off

ARG TARGETOS
ARG TARGETARCH
ENV GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64}
ENV GOEXPERIMENT=greenteagc

WORKDIR /build

ADD go.mod go.sum ./
# relaykit and tokenkit are local submodules referenced via replace; their
# go.mod files must be present for go mod download to resolve the main module graph.
ADD relaykit/go.mod ./relaykit/go.mod
ADD tokenkit/go.mod ./tokenkit/go.mod
RUN go mod download

COPY . .
COPY --from=builder /build/web/dist ./web/dist
# [FORK] 版本号：优先 --build-arg VERSION，其次 VERSION 文件，最后从 .git/HEAD 生成「日期-短sha」
ARG VERSION=
RUN v="$VERSION"; \
    if [ -z "$v" ] && [ -s VERSION ]; then v="$(cat VERSION)"; fi; \
    if [ -z "$v" ] && [ -f .git/HEAD ]; then \
        ref="$(cat .git/HEAD)"; \
        case "$ref" in \
            ref:*) sha="$(cat ".git/${ref#ref: }" 2>/dev/null || awk -v r="${ref#ref: }" '$2==r{print $1; exit}' .git/packed-refs 2>/dev/null)";; \
            *) sha="$ref";; \
        esac; \
        if [ -n "$sha" ]; then v="$(date -u +%Y%m%d)-$(printf '%s' "$sha" | cut -c1-7)"; fi; \
    fi; \
    case "$v" in *[!A-Za-z0-9._+-]*) v="" ;; esac; \
    go build -pgo="$(go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo" -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$v'" -o new-api

FROM debian:bookworm-slim@sha256:f06537653ac770703bc45b4b113475bd402f451e85223f0f2837acbf89ab020a

# [FORK] 拉取 bookworm 最新安全更新，覆盖基础镜像自带 deb 包的已知 CVE（上游 Dockerfile 不做 apt upgrade）
RUN apt-get update \
    && apt-get -y upgrade \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libasan8 wget \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

COPY --from=builder2 /build/new-api /
COPY LICENSE NOTICE THIRD-PARTY-LICENSES.md /licenses/
EXPOSE 3000
WORKDIR /data
ENTRYPOINT ["/new-api"]
