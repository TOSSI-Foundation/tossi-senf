# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

FROM golang:1.27.1-bookworm@sha256:648f440f42a0958804efb24df176f806f9d353b41f1c0627f666428e40310f6b AS builder

# TossiCore's Tossi-libs (build context "tossilibs", as for every TossiCore NF): go.mod replaces it with
# ../tossi-libs, so it sits at /src/tossi-libs next to /src/senf
ARG VERSION=dev
WORKDIR /src/senf
COPY --from=tossilibs . /src/tossi-libs
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TOSSI_LDFLAGS
RUN make build VERSION=${VERSION} ${TOSSI_LDFLAGS:+TOSSI_LDFLAGS="$TOSSI_LDFLAGS"}

# the test AF (tools/af), its own image: the NMS runs it next to the SenF for a sensing test (build with --target af).
# Before the senf stage: a build without --target makes the last stage, which stays the SenF.
FROM builder AS af-build
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/af ./tools/af
FROM alpine:3.24@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b AS af
COPY --from=af-build /out/af /usr/local/bin/af
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/af"]

FROM alpine:3.24@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b AS senf

ARG VERSION=dev
ARG VCS_URL=unknown
ARG VCS_REF=unknown
ARG BUILD_DATE=unknown

LABEL org.opencontainers.image.source="${VCS_URL}" \
    org.opencontainers.image.version="${VERSION}" \
    org.opencontainers.image.created="${BUILD_DATE}" \
    org.opencontainers.image.revision="${VCS_REF}" \
    org.opencontainers.image.title="senf" \
    org.opencontainers.image.description="TOSSI Core SenF Network Function" \
    org.opencontainers.image.vendor="TOSSI" \
    org.opencontainers.image.licenses="Apache-2.0"

COPY --from=builder /src/senf/bin/senf /usr/local/bin/senf
COPY config/senfcfg.yaml /etc/senf/senfcfg.yaml

USER 65532:65532
# SBI (TCP) and Ns (SCTP)
EXPOSE 8000 38500/sctp
ENTRYPOINT ["/usr/local/bin/senf"]
CMD ["-config", "/etc/senf/senfcfg.yaml"]
