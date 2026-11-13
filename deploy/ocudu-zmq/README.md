<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Sensing agent next to an OCUDU gNB (ZMQ radio)

`tools/sensagent` (`make build` builds `bin/senf`; build the agent with `CGO_ENABLED=0 go build -o bin/sensagent ./tools/sensagent`) runs in the gNB container's network namespace. It uses the gNB's real downlink samples as the transmitted sensing waveform, emulates drone echoes on them, and reports to the SenF over Ns. The method is in `docs/senf-math.md` 7.9.

| File | What |
|---|---|
| `gnb_zmq.yml` | OCUDU gNB, band n3, 20 MHz, gNB ID 411, N2 to the AMF at 192.168.1.113 (the lab test cell of the LMF work) |
| `gnb_zmq_testue.yml` | the same with an OCUDU test mode UE loading the PDSCH, for runs without a UE |
| `ue_zmq.conf` | srsUE receiving the downlink through the agent (rx_port 2100) |
| `run-alone.sh <name> <s> [agent flags]` | gNB (test mode) + agent as both radio peers |
| `run-tap.sh <name> <s> [agent flags]` | gNB + agent + srsUE (the agent relays the downlink to the UE); `PING=1` loads the downlink with UE traffic when the core gives a PDU session |

The containers use the Docker macvlan `gnbnet` (gNB 172.20.0.30) and `alpine:3.23` for the static agent binary.

Agent modes:

- `-capture f -samples n`: write the relayed downlink (complex float32).
- `-replay f [-skip s] [-targets n -at t]`: one CPI of sensing on a capture, printed.
- `-senf <Ns address> -bind 172.20.0.30 [-targets n -seed s -truth f]`: live sensing, reporting as gNB 411 to the SenF.

Example against the lab SenF:

```bash
NS=$(kubectl -n aether-5gc get svc senf-ns -o jsonpath='{.spec.clusterIP}')
./run-alone.sh live 120 -senf "$NS" -bind 172.20.0.30 -targets 3 -truth /out/truth.jsonl
```
