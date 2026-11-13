#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# OCUDU gNB (ZMQ, test mode UE loading the downlink) + SenF sensing agent as
# both radio peers, no UE, on this host (gnbnet 172.20.0.30, N2 to the lab
# AMF). Stops only the containers it started.
#   run-alone.sh <name> <seconds> [sensagent flags...]
set -u
NAME=$1; SECS=$2; shift 2
DIR=$(cd "$(dirname "$0")" && pwd)
OUT=$DIR/out/$NAME
BIN=${BIN:-$DIR/../../bin}
GNB_IMG=${GNB_IMG:-ocudu/ocudu:dev-a91a0f8e5}
mkdir -p "$OUT"; chmod 777 "$OUT"
for c in senf-agent senf-ocudu-gnb; do docker rm -f $c >/dev/null 2>&1; done
docker run -d --name senf-ocudu-gnb --network gnbnet --ip 172.20.0.30 \
  --cap-add SYS_NICE --ulimit rtprio=99 \
  -v "$DIR":/cfg:ro -v "$OUT":/out "$GNB_IMG" gnb -c /cfg/gnb_zmq_testue.yml >/dev/null
sleep 4
docker run -d --name senf-agent --network container:senf-ocudu-gnb \
  -v "$BIN":/bin-senf:ro -v "$OUT":/out -v "$DIR":/cfg:ro alpine:3.23 \
  /bin-senf/sensagent -standalone tcp://127.0.0.1:2001 "$@" >/dev/null
sleep "$SECS"
docker logs senf-agent > "$OUT/agent.log" 2>&1
docker stop -t 5 senf-agent >/dev/null; docker stop -t 20 senf-ocudu-gnb >/dev/null
docker logs senf-ocudu-gnb > "$OUT/gnb-stdout.txt" 2>&1
for c in senf-agent senf-ocudu-gnb; do docker rm $c >/dev/null 2>&1; done
tail -4 "$OUT/agent.log"
