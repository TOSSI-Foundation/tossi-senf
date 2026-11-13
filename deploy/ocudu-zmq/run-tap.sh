#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# OCUDU gNB (ZMQ) + SenF sensing agent tap + srsUE on this host, against the
# lab AMF. The three containers share the gNB's network namespace on the
# gnbnet macvlan (172.20.0.30). Stops only the containers it started.
#   run-tap.sh <name> <seconds> [sensagent flags...]
# Env: PING (1: the UE pings 192.168.250.1 to load the downlink).
set -u
NAME=$1; SECS=$2; shift 2
DIR=$(cd "$(dirname "$0")" && pwd)
OUT=$DIR/out/$NAME
BIN=${BIN:-$DIR/../../bin}
GNB_IMG=${GNB_IMG:-ocudu/ocudu:dev-a91a0f8e5}
UE_IMG=${UE_IMG:-srsue:23.11}
mkdir -p "$OUT"; chmod 777 "$OUT"
for c in senf-srsue senf-tap senf-ocudu-gnb; do docker rm -f $c >/dev/null 2>&1; done
docker run -d --name senf-ocudu-gnb --network gnbnet --ip 172.20.0.30 \
  --cap-add SYS_NICE --ulimit rtprio=99 \
  -v "$DIR":/cfg:ro -v "$OUT":/out "$GNB_IMG" gnb -c /cfg/gnb_zmq.yml >/dev/null
sleep 4
docker run -d --name senf-tap --network container:senf-ocudu-gnb \
  -v "$BIN":/bin-senf:ro -v "$OUT":/out alpine:3.23 /bin-senf/sensagent "$@" >/dev/null
sleep 1
docker run -d --name senf-srsue --network container:senf-ocudu-gnb \
  --cap-add NET_ADMIN --cap-add SYS_NICE --device /dev/net/tun \
  -v "$DIR":/cfg:ro -v "$OUT":/out "$UE_IMG" /cfg/ue_zmq.conf >/dev/null
end=$((SECONDS + SECS)); pinged=0
while [ $SECONDS -lt $end ]; do
  if [ "${PING:-}" = 1 ] && [ $pinged = 0 ] && docker logs senf-srsue 2>&1 | grep -q 'PDU Session Establishment successful'; then
    docker exec -d senf-srsue sh -c 'ping -I tun_srsue -i 0.002 -s 1200 192.168.250.1 > /out/ping.txt 2>&1'
    pinged=1
  fi
  sleep 1
done
docker logs senf-srsue > "$OUT/ue-stdout.txt" 2>&1
docker logs senf-tap > "$OUT/tap.log" 2>&1
docker stop -t 10 senf-srsue >/dev/null; docker stop -t 5 senf-tap >/dev/null; docker stop -t 20 senf-ocudu-gnb >/dev/null
docker logs senf-ocudu-gnb > "$OUT/gnb-stdout.txt" 2>&1
for c in senf-srsue senf-tap senf-ocudu-gnb; do docker rm $c >/dev/null 2>&1; done
grep -E "PDU Session|Attach|RRC" "$OUT/ue-stdout.txt" | head -5; tail -3 "$OUT/tap.log"
