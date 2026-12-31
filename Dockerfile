FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY configs/tsfp-certs ./configs/tsfp-certs
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/rei-nation ./cmd/rei-nation && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/tsfp-relay ./cmd/tsfp-relay && \
    install -d -m 0755 /out/tsfp-certs && \
    install -m 0444 configs/tsfp-certs/fesl-cert.pem /out/tsfp-certs/fesl-cert.pem && \
    install -m 0400 configs/tsfp-certs/fesl-key.pem /out/tsfp-certs/fesl-key.pem && \
    cp /usr/local/go/LICENSE /out/Go-LICENSE.txt

FROM scratch AS tsfp-relay
COPY --from=build /out/tsfp-relay /tsfp-relay
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/Go-LICENSE.txt /licenses/Go-LICENSE.txt
COPY LICENSE THIRD_PARTY_NOTICES.md /licenses/
USER 65534:65534
ENTRYPOINT ["/tsfp-relay"]

FROM scratch AS server
COPY --from=build /out/rei-nation /rei-nation
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/Go-LICENSE.txt /licenses/Go-LICENSE.txt
COPY LICENSE THIRD_PARTY_NOTICES.md /licenses/
COPY --from=build --chown=65534:65534 /out/tsfp-certs /tsfp-certs
USER 65534:65534
EXPOSE 10600/tcp 5000/tcp 3658/tcp 3658/udp 3659/udp 9999/udp
EXPOSE 11100/tcp 10901/udp 6000/udp
EXPOSE 21000/tcp 21001/tcp 21002/tcp 21002/udp 21003/tcp 21080/tcp
EXPOSE 18040/tcp 18041/tcp 18041/udp 18042/tcp 18043/tcp
EXPOSE 18070/tcp 18071/tcp 18071/udp 18072/tcp
ENTRYPOINT ["/rei-nation"]
