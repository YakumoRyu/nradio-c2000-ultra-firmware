package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

const fieldScan = `^CELLSCAN: 3,"00101",3300240,100,4E,111,222,,,,1,-64,-20,60,,620016`
const fieldLock = `AT^NRFREQLOCK=1,1,1,"78","620016","1"`
const fieldTrial = `AT^NRFREQLOCK=2,0,1,"78","620016","1","100"`
const fieldReply = "^NRFREQLOCK: 1\n1,1\n78,620016,1\nOK"

func fieldRequest() relockRequest {
	return relockRequest{NR: manualRadioLock{bandLockDTO: bandLockDTO{Type: 1, Bands: "78", ARFCNs: "620016", SCSTypes: "1"}, Mobility: 1}, LTE: &manualRadioLock{}}
}

func TestRelockRanksMeasuredRequestedCells(t *testing.T) {
	lines := []string{
		strings.ReplaceAll(fieldScan, "00101", "00102"),
		strings.ReplaceAll(fieldScan, "-64", "99"),
		strings.ReplaceAll(fieldScan, ",1,-64", ",0,-50"),
		strings.ReplaceAll(fieldScan, "620016", "620112"),
		strings.ReplaceAll(fieldScan, ",100,", ",1008,"),
		strings.ReplaceAll(fieldScan, "4E", "4D"),
		strings.ReplaceAll(fieldScan, ",100,", ",82,"),
		strings.ReplaceAll(strings.ReplaceAll(fieldScan, ",100,", ",83,"), ",60,,", ",40,,"),
		strings.ReplaceAll(strings.ReplaceAll(fieldScan, ",100,", ",84,"), "-64", "-70"),
		strings.TrimSuffix(fieldScan, ",620016"),                                          // kHz-only B025 reply
		strings.ReplaceAll(strings.TrimSuffix(fieldScan, ",620016"), "3300240", "620016"), // older ARFCN reply
		fieldScan,
	}
	req := fieldRequest()
	channels, err := req.channels()
	if err != nil {
		t.Fatal(err)
	}
	got := rankedScanCells(lines, channels, "00101")
	if len(got) != 4 || got[0].PCI != 82 || got[1].PCI != 100 || got[2].PCI != 83 || got[3].PCI != 84 || *got[0].SINR != 30 || *got[0].RSRQ != -10 {
		t.Fatalf("unexpected ranking: %+v", got)
	}
	if got := rankedScanCells(lines[:6], channels, "00101"); len(got) != 0 {
		t.Fatal("ineligible cells", got)
	}
	req.NR.SCSTypes = ""
	if _, err := req.channels(); err == nil {
		t.Fatal("accepted missing SCS")
	}
	req = fieldRequest()
	req.NR.ARFCNs = "620016,620112"
	if _, err := req.channels(); err == nil {
		t.Fatal("accepted inconsistent lengths")
	}
	req.NR.Bands = "78,78"
	req.NR.SCSTypes = "1,1"
	channels, err = req.channels()
	if err != nil || len(channels) != 2 || req.NR.command("^NRFREQLOCK") != `AT^NRFREQLOCK=1,1,2,"78,78","620016,620112","1,1"` {
		t.Fatal(channels, err)
	}
}

func TestRelockConfirmsServingCellAndRestoresOnFailure(t *testing.T) {
	for _, scenario := range []string{"strongest", "empty", "wrong-trial", "wrong-after-frequency", "lock-readback-mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			m := scanRig(t)
			m.nr = fieldReply
			baseCall := m.q.call
			tried, released := false, false
			offAfterFinal, activated, dialedUnderTrial := false, false, false
			ok := func(reply string) map[string]any { return map[string]any{"status": "success", "response": reply} }
			m.q.call = func(ctx context.Context, obj, method string, p map[string]any) (map[string]any, error) {
				cmd, _ := p["at_cmd"].(string)
				if released && cmd == "AT+CFUN=0" {
					offAfterFinal = true
				}
				if offAfterFinal && cmd == "AT+CFUN=1" {
					activated = true
				}
				if cmd == "AT^NDISDUP=1,1" && tried && !released {
					dialedUnderTrial = true
				}
				switch cmd {
				case "AT^MONSC":
					reply := "^MONSC: NR,001,01,424110,0,12,12D,123,-90,-14,-1\nOK"
					if tried && scenario != "wrong-trial" && (!released || activated && scenario != "wrong-after-frequency") {
						reply = "^MONSC: NR,001,01,620016,1,34,64,345,-66,-10,29\nOK"
					}
					return ok(reply), nil
				case "AT^LTEFREQLOCK?":
					return ok("^LTEFREQLOCK: 0\nOK"), nil
				case fieldTrial:
					tried = true
					m.nr = "^NRFREQLOCK: 2\n0,1\n78,620016,1,100\nOK"
					return ok("OK"), nil
				case fieldLock:
					released = true
					if scenario == "lock-readback-mismatch" && m.nr != "^NRFREQLOCK: 0\nOK" && m.radio {
						return ok("OK"), nil // acknowledges but retains the trial configuration
					}
					m.nr = fieldReply
					return ok("OK"), nil
				}
				if strings.HasPrefix(cmd, "AT^CELLSCAN=") {
					if cmd != `AT^CELLSCAN=3,"00101",620016,,,1` || m.data || !m.radio {
						return nil, fmt.Errorf("wrong scan conditions")
					}
					lines := []string{"OK"}
					if scenario != "empty" {
						lines = []string{strings.ReplaceAll(strings.ReplaceAll(fieldScan, ",100,", ",32,"), "-64", "-82"), fieldScan, "OK"}
					}
					for _, line := range lines {
						event, _ := json.Marshal(map[string]any{"port": "/dev/mock", "raw_line": line})
						m.q.handleEvent(event)
					}
					return map[string]any{"status": "success"}, nil
				}
				return baseCall(ctx, obj, method, p)
			}
			req := fieldRequest()
			channels, _ := req.channels()
			result, err := m.q.relockNR(context.Background(), req, channels, time.Second)
			if scenario == "strongest" {
				if !activated || dialedUnderTrial {
					t.Fatal("final profile did not own the data registration")
				}
				if err != nil || result.Serving == nil || result.Serving.PCI != 100 || result.Serving.RSRP != -66 || len(result.Cells) != 2 {
					t.Fatal(result, err)
				}
			} else if err == nil || result.Serving != nil || !strings.Contains(err.Error(), "已恢复") {
				t.Fatal("wrong success or missing recovery", result, err)
			}
			if !m.radio || !m.data || m.nr != fieldReply || (scenario == "empty" && tried) {
				t.Fatal("original frequency, mobility or data lost", m.commands, m.nr)
			}
			if _, err := os.Stat(m.q.journalPath()); !os.IsNotExist(err) {
				t.Fatal("transaction still pending", err)
			}
		})
	}
}

func TestRelockExcludesSecondScanAndSecondSubmit(t *testing.T) {
	s := &WSServer{client: &ATClient{q: &qmodemBackend{}}, relock: relockStatus{ID: 23, Phase: "running"}}
	for _, command := range []string{"AT^CELLSCAN=3", relockPrefix + "{}", "AT+CFUN=0"} {
		if got := s.handleRelock(command); got == nil || got.Success {
			t.Fatal("did not exclude", command)
		}
	}
	if got := s.startCellScan("AT^CELLSCAN"); got.Success {
		t.Fatal("racing scan was accepted")
	}
	if status := s.handleRelock(relockQuery); !status.Success || !strings.Contains(*status.Data, "running") {
		t.Fatal(status)
	}
	s.relock = relockStatus{}
	s.scan.running = true
	if got := s.handleRelock(relockPrefix + "{}"); got.Success {
		t.Fatal("allowed relock during existing scan")
	}
}
