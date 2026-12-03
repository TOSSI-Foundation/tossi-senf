#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# Sionna bench (README.md): the OCUDU gNB with the sensing inside it, its
# radio and the air replaced by the echo paths of a Sionna RT run, applied by
# the monostatic emulator (sensagent -mono -sionna) on a 2 x 2 receive array.
# The gNB reports over Ns to the SenF of a running TOSSI Core; a test AF
# subscribes through the NEF. Scores the detections and the AF's objects
# against Sionna's truth.
#
#   SCENE=dev|blind OUT=<dir> [SECS=230] [TXDBM=43] ./run.sh
#
# Needs: kubectl to the core (namespace tossi-core, or NS_K8S), Docker with a
# macvlan network GNB_NET on which GNB_ADDR reaches the AMF, the gNB image
# GNB_IMG (Dockerfile.gnb) and bin/sensagent and bin/af of this repository
# (make tools). Stops only its own containers (senf-bench-gnb, senf-bench-emu).
set -eu
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
SCENE=${SCENE:-dev}; SECS=${SECS:-230}; TXDBM=${TXDBM:-43}
OUT=$(mkdir -p "${OUT:-$HERE/out/$SCENE}" && cd "${OUT:-$HERE/out/$SCENE}" && pwd)
GNB_IMG=${GNB_IMG:-ocudu/ocudu:sensing}
GNB_NET=${GNB_NET:-gnbnet}
GNB_ADDR=${GNB_ADDR:?set GNB_ADDR, the gNB address on GNB_NET}
K="kubectl -n ${NS_K8S:-tossi-core}"
HOST=$(kubectl get node -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')
AMF_ADDR=${AMF_ADDR:-$($K get svc amf -o jsonpath='{.spec.externalIPs[0]}')}
SENF_NS=${SENF_NS:-$($K get svc senf-ns -o jsonpath='{.spec.externalIPs[0]}')}
NEF="https://$($K get svc nef -o jsonpath='{.spec.clusterIP}'):29505"
$K get secret 5g-control-plane-ca -o jsonpath='{.data.ca\.crt}' | base64 -d > "$OUT/ca.crt"

# the gNB's receive panel in each scene (export_paths.py rx position on the scene's flat earth)
case $SCENE in
dev)   LAT=28.6129409; LON=77.2290487; H=26.68 ;;
blind) LAT=28.6134321; LON=77.2280923; H=16.87 ;;
*) echo "SCENE is dev or blind"; exit 1 ;;
esac
gunzip -c "$HERE/paths-$SCENE-3750.json.gz" > "$OUT/paths.json"
sed "s/@AMF_ADDR@/$AMF_ADDR/; s/@GNB_ADDR@/$GNB_ADDR/g" "$HERE/gnb.yml" > "$OUT/gnb.yml"
chmod 777 "$OUT"; rm -f "$OUT"/dets.jsonl "$OUT"/sensing.log "$OUT"/truth.jsonl "$OUT"/notifications.jsonl

for c in senf-bench-emu senf-bench-gnb; do docker rm -f $c >/dev/null 2>&1 || true; done
docker run -d --name senf-bench-gnb --network "$GNB_NET" --ip "$GNB_ADDR" \
  --cap-add SYS_NICE --ulimit rtprio=99 -v "$OUT":/out "$GNB_IMG" \
  gnb -c /out/gnb.yml sensing --senf_addr "$SENF_NS" \
  --latitude $LAT --longitude $LON --height_m $H --bearing_deg 0 >/dev/null
sleep 3
docker run -d --name senf-bench-emu --network container:senf-bench-gnb \
  -v "$REPO/bin":/bin-senf:ro -v "$OUT":/out alpine:3.23 \
  /bin-senf/sensagent -standalone tcp://127.0.0.1:2001 -mono -nh 2 -nv 2 -sionna /out/paths.json \
  -txpower "$TXDBM" -nf 5 -truth /out/truth.jsonl >/dev/null
sleep 20
timeout $((SECS - 25)) "$REPO/bin/af" -nef "$NEF" -cacert "$OUT/ca.crt" -sni nef -listen "$HOST:19000" \
  -lat $LAT -lon $LON -radius 800 -mode PERIODIC -interval 2 -max 40 -save "$OUT/notifications.jsonl" > "$OUT/af.log" 2>&1 || true
docker stop -t 5 senf-bench-emu >/dev/null; docker stop -t 20 senf-bench-gnb >/dev/null
docker logs senf-bench-emu > "$OUT/emulator.log" 2>&1
docker inspect -f '{{.State.ExitCode}}' senf-bench-gnb > "$OUT/gnb-exit-code.txt"
for c in senf-bench-emu senf-bench-gnb; do docker rm $c >/dev/null; done
$K logs deploy/senf --since=$((SECS / 60 + 2))m > "$OUT/senf.log"

T0=$(grep -o -i -E 'first receive record"? +ts=[0-9]+' "$OUT/sensing.log" | head -1 | grep -o '[0-9]*$')
python3 -I "$HERE/score-mono.py" "$OUT/dets.jsonl" "$OUT/truth.jsonl" "$(python3 -c "print($T0 / 23.04e6)")" | tee "$OUT/score.txt"
echo "AF notifications: $(wc -l < "$OUT/notifications.jsonl")" | tee -a "$OUT/score.txt"
python3 -I "$HERE/score-af.py" "$OUT" $LAT $LON $H | tee -a "$OUT/score.txt"
echo "gNB exit code: $(cat "$OUT/gnb-exit-code.txt")" | tee -a "$OUT/score.txt"
