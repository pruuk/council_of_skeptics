# syntax=docker/dockerfile:1

FROM golang:1.25-bookworm AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/skeptics ./cmd/skeptics

FROM node:22-bookworm-slim

ARG CLAUDE_CODE_VERSION=2.1.337
ARG GEMINI_CLI_VERSION=0.29.5

RUN apt-get update && \
    apt-get install -y --no-install-recommends git ca-certificates && \
    rm -rf /var/lib/apt/lists/*

RUN npm install -g \
      "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
      "@google/gemini-cli@${GEMINI_CLI_VERSION}" && \
    npm cache clean --force

COPY --from=builder /out/skeptics /usr/local/bin/skeptics

# Use non-colliding UIDs/GIDs (node:22-bookworm-slim already defines node as 1000:1000).
RUN groupadd --gid 10000 skeptics && \
    useradd --uid 10000 --gid 10000 --create-home --home-dir /home/skeptics --shell /bin/sh skeptics && \
    groupadd --gid 10001 skeptics-reviewer && \
    useradd --uid 10001 --gid 10001 --create-home --home-dir /home/skeptics-reviewer --shell /bin/sh skeptics-reviewer

USER skeptics
WORKDIR /tmp
ENTRYPOINT ["skeptics"]
