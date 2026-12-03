#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Deploy the SenF into a running TOSSI Core.
#
#   IMAGE=docker.io/tossi/senf:<tag> deploy/deploy-senf.sh   (the same files as tossi-deploy deps/senf/files)
#
# TOSSI Core mints a new private CA on every fresh install, so the SenF
# certificate is issued here from the CA that is live now (as for the NEF);
# re-run after a core reinstall.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
NS=${NS:-tossi-core}
IMAGE=${IMAGE:?set IMAGE, e.g. docker.io/tossi/senf:0.3.0}
K="kubectl"
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT
cd "$WORK"

echo "[1/4] extract TOSSI Core's live private CA"
$K get secret 5g-control-plane-ca-private -n "$NS" -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
$K get secret 5g-control-plane-ca-private -n "$NS" -o jsonpath='{.data.ca\.key}' | base64 -d > ca.key
[ -s ca.crt ] && [ -s ca.key ] || { echo "[-] could not read the CA - is TOSSI Core installed?"; exit 1; }

echo "[2/4] issue a SenF certificate from that CA"
openssl genrsa -out senf.key 2048 2>/dev/null
cat > senf.cnf <<'CNF'
[req]
distinguished_name=dn
req_extensions=v3
prompt=no
[dn]
CN=senf
[v3]
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth,clientAuth
subjectAltName=DNS:senf,DNS:senf.tossi-core,DNS:senf.tossi-core.svc,DNS:senf.tossi-core.svc.cluster.local
CNF
openssl req -new -key senf.key -out senf.csr -config senf.cnf 2>/dev/null
openssl x509 -req -in senf.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
    -out senf.crt -days 3650 -sha256 -extfile senf.cnf -extensions v3 2>/dev/null
openssl verify -CAfile ca.crt senf.crt | sed 's/^/    /'

echo "[3/4] (re)create the senf-certs secret"
$K create secret tls senf-certs --cert=senf.crt --key=senf.key -n "$NS" \
    --dry-run=client -o yaml | $K apply -f - | sed 's/^/    /'

echo "[4/4] apply the SenF manifests"
sed "s#docker.io/tossi/senf:TAG#$IMAGE#" "$HERE/senf.yaml" | $K apply -f - | sed 's/^/    /'
# Ns for gNBs outside the cluster: the same external address as the AMF's
# N2 (the node IP), port 38500
EXT=$($K get svc amf -n "$NS" -o jsonpath='{.spec.externalIPs[0]}' 2>/dev/null || true)
if [ -n "$EXT" ]; then
	$K patch svc senf-ns -n "$NS" --type merge -p "{\"spec\":{\"externalIPs\":[\"$EXT\"]}}" | sed 's/^/    /'
	echo "    Ns for gNBs: $EXT:38500 (SCTP)"
fi
$K rollout restart deployment/senf -n "$NS" >/dev/null 2>&1 || true
$K rollout status deployment/senf -n "$NS" --timeout=180s | sed 's/^/    /'

echo
echo "NRF registration:"
for _ in $(seq 20); do
	if $K logs -n "$NS" deploy/senf 2>/dev/null | grep -q "TossiCore SENF ready"; then break; fi
	sleep 2
done
$K logs -n "$NS" deploy/senf 2>/dev/null | grep -iE "registered in the NRF|NRF registration|TossiCore SENF ready" | tail -2 | sed 's/^/    /'
