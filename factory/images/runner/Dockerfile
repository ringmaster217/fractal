# The runner image for this factory (see runners/linux.yaml). Keep the versions
# in step with go.mod, web/.nvmrc and GOLANGCI_LINT_VERSION in the Makefile, and
# bump the tag in runners/linux.yaml when you change this file.
FROM node:26-trixie AS node

# Debian trixie with git, make and the C compiler that `go test -race` needs.
FROM golang:1.27.5-trixie

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

# Media tests skip when these are missing, so the gate would pass untested.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ffmpeg libchromaprint-tools \
    && rm -rf /var/lib/apt/lists/*

RUN GOBIN=/usr/local/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 \
    && go clean -cache -modcache \
    && rm -rf /go/pkg && mkdir -m 1777 /go/pkg

# Let go.mod ask for a newer toolchain than the image has.
ENV GOTOOLCHAIN=auto
