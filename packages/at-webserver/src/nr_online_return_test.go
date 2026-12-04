package main

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

func returnFixture() relockRequest {
	req := fieldRequest()
	req.Return = &onlineReturn{ARFCN: 424110, SCS: 0, SourcePCI: 100, PLMN: "00101", PCI: 100, RSRP: -76, MinSINR: 0, Expected: fieldLock, Seen: time.Now().Unix()}
	return req
}

func TestOnlineReturnOnlyUsesLiveQualifiedNeighbor(t *testing.T) {
	channel := nrChannel{Band: 78, ARFCN: 620016, SCS: 1}
	r := returnFixture().Return
	for _, test := range []struct {
		raw string
		ok  bool
	}{
		{"^MONNC: NR,424110,64,-70,-10,20", false},
		{"^MONNC: NR,620016,64,-157,-44,-24", false},
		{"^MONNC: NR,620016,64,-75,-44,18", false},
		{"^MONNC: NR,620016,64,-76,-11,19", true},
	} {
		if _, ok := measuredNeighbor(test.raw, channel, r); ok != test.ok {
			t.Fatal(test.raw, ok)
		}
	}
	fields := make([]string, 35)
	fields[0], fields[2], fields[22] = "424110", "100", "1"
	fields[23], fields[24], fields[25], fields[26] = "100", "620016", "-72", "18"
	if row, ok := measuredNeighbor("^NRSSBID: "+strings.Join(fields, ","), channel, r); !ok || row.RSRQ != nil || row.PCI != 100 {
		t.Fatal(row, ok)
	}
	fields[0] = "424111"
	if _, ok := measuredNeighbor("^NRSSBID: "+strings.Join(fields, ","), channel, r); ok {
		t.Fatal("stale beam anchor")
	}
}

func TestOnlineReturnNeverScansOrDropsAnUnconfirmedFallback(t *testing.T) {
	for _, mode := range []string{"not-visible", "busy", "stale", "external-lock", "changed-serving", "eligible"} {
		t.Run(mode, func(t *testing.T) {
			m := scanRig(t)
			m.nr = fieldReply
			req := returnFixture()
			if mode == "stale" {
				req.Return.Seen -= 60
			}
			if mode == "external-lock" {
				m.nr = "^NRFREQLOCK: 0\nOK"
			}
			if mode == "busy" {
				m.busy = true
			}
			original := m.q.call
			activated, down, written := false, false, false
			var mutations []string
			ok := func(v string) (map[string]any, error) { return map[string]any{"status": "success", "response": v}, nil }
			m.q.call = func(ctx context.Context, obj, method string, p map[string]any) (map[string]any, error) {
				cmd, _ := p["at_cmd"].(string)
				if strings.HasPrefix(cmd, "AT^CELLSCAN") {
					t.Fatal("offline scan on automatic return")
				}
				if strings.Contains(cmd, "=") {
					mutations = append(mutations, cmd)
				}
				switch cmd {
				case "AT^MONSC":
					f, scs, pci := "424110", "0", "64"
					if mode == "changed-serving" {
						pci = "65"
					}
					if activated {
						f, scs, pci = "620016", "1", "65"
					}
					return ok("^MONSC: NR,001,01," + f + "," + scs + ",1," + pci + ",1,-76,-11,18\nOK")
				case "AT^MONNC":
					frequency := "620016"
					if mode == "not-visible" {
						frequency = strconv.Itoa(req.Return.ARFCN)
					}
					return ok("^MONNC: NR," + frequency + ",64,-77,-11,17\nOK")
				case "AT^NRSSBID?":
					return ok("OK")
				case fieldLock:
					written = true
					return ok("OK")
				case "AT+CFUN=0":
					down = written
				case "AT+CFUN=1":
					activated = down
				}
				return original(ctx, obj, method, p)
			}
			channels, _ := req.channels()
			result, err := m.q.relockNR(context.Background(), req, channels, time.Second)
			if mode != "eligible" {
				if err == nil || result.Attempted || len(mutations) > 0 {
					t.Fatal(mode, result, err, mutations)
				}
				return
			}
			if err != nil || !result.Attempted || result.Serving == nil || result.Serving.ARFCN != 620016 || result.Serving.PCI != 101 || !m.data {
				t.Fatal(result, err, mutations)
			}
		})
	}
}
