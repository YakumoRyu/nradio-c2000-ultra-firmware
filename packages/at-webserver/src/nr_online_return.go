package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

const returnPrefix = "AT+NRRETURN="

// This path consumes a short-lived, positive online measurement. It never invokes CELLSCAN.
type onlineReturn struct {
	ARFCN     int    `json:"source_arfcn"`
	SCS       int    `json:"source_scs"`
	SourcePCI int    `json:"source_pci"`
	PLMN      string `json:"plmn"`
	PCI       int    `json:"pci"`
	RSRP      int    `json:"rsrp"`
	MinSINR   int    `json:"min_sinr"`
	Expected  string `json:"expected"`
	Seen      int64  `json:"seen"`
}

func (r *onlineReturn) valid() bool {
	age := time.Now().Unix() - r.Seen
	return age >= 0 && age <= 25 && plmnDigits.MatchString(r.PLMN) && r.ARFCN >= 0 && r.ARFCN <= 3279165 &&
		r.SCS >= 0 && r.SCS <= 4 && r.SourcePCI >= 0 && r.SourcePCI <= 1007 && r.PCI >= 0 && r.PCI <= 1007 &&
		r.RSRP >= -110 && r.RSRP <= -31 && r.MinSINR >= -5 && r.MinSINR <= 20
}

func neighborPower(channel nrChannel, expectedPCI int, freq, pci, power, sinr string, base, minSINR int) (measuredNR, bool) {
	f, e1 := strconv.Atoi(strings.TrimSpace(freq))
	p, e2 := strconv.ParseUint(strings.TrimSpace(pci), base, 16)
	rsrp, e3 := strconv.Atoi(strings.TrimSpace(power))
	quality := signalMetric(strings.TrimSpace(sinr), 1, -23, 50)
	if e1 != nil || e2 != nil || e3 != nil || f != channel.ARFCN || int(p) != expectedPCI || rsrp < -110 || rsrp > -31 || quality == nil || *quality < float64(minSINR) {
		return measuredNR{}, false
	}
	return measuredNR{nrChannel: channel, PCI: expectedPCI, RSRP: rsrp, SINR: quality}, true
}

func measuredNeighbor(raw string, channel nrChannel, request *onlineReturn) (measuredNR, bool) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if body, ok := strings.CutPrefix(line, "^MONNC:"); ok {
			f := strings.Split(strings.TrimSpace(body), ",")
			if len(f) != 6 || f[0] != "NR" {
				continue
			}
			row, matched := neighborPower(channel, request.PCI, f[1], f[2], f[3], f[5], 16, request.MinSINR)
			row.RSRQ = signalMetric(f[4], 1, -30, 0)
			if matched && row.RSRQ != nil {
				return row, true
			}
		}
		if body, ok := strings.CutPrefix(line, "^NRSSBID:"); ok {
			f := strings.Split(strings.TrimSpace(body), ",")
			if len(f) < 23 || f[0] != strconv.Itoa(request.ARFCN) || f[2] != strconv.Itoa(request.SourcePCI) {
				continue
			}
			count, e := strconv.Atoi(f[22])
			if e != nil || count < 0 || count > (len(f)-23)/12 {
				continue
			}
			for i := 0; i < count; i++ {
				k := 23 + i*12
				row, matched := neighborPower(channel, request.PCI, f[k+1], f[k], f[k+2], f[k+3], 10, request.MinSINR)
				if matched {
					return row, true
				}
			}
		}
	}
	return measuredNR{}, false
}

func (q *qmodemBackend) confirmOnlineNeighbor(ctx context.Context, req relockRequest, target nrChannel, plmn string) (measuredNR, error) {
	r := req.Return
	if !r.valid() || r.PLMN != plmn || target.ARFCN == r.ARFCN && target.SCS == r.SCS ||
		(r.Expected != req.NR.command("^NRFREQLOCK") && r.Expected != "AT^NRFREQLOCK=0") {
		return measuredNR{}, errors.New("在线测量已失效")
	}
	if err := q.checkLock(ctx, "^NRFREQLOCK", r.Expected); err != nil {
		return measuredNR{}, err
	}
	reply, err := q.scanAT(ctx, "AT^MONSC")
	f := servingFields(reply.Text())
	if err != nil || len(f) < 11 || f[0] != "NR" || f[1]+f[2] != plmn || f[3] != strconv.Itoa(r.ARFCN) || f[4] != strconv.Itoa(r.SCS) {
		return measuredNR{}, errors.New("备用服务小区已变化")
	}
	sourcePCI, err := strconv.ParseUint(f[6], 16, 16)
	if err != nil || int(sourcePCI) != r.SourcePCI {
		return measuredNR{}, errors.New("备用服务 PCI 已变化")
	}
	for _, command := range []string{"AT^MONNC", "AT^NRSSBID?"} {
		reply, err := q.scanAT(ctx, command)
		if err != nil {
			continue
		}
		if row, ok := measuredNeighbor(reply.Text(), target, r); ok {
			state, err := q.scanAT(ctx, "AT^RRCSTAT?")
			if err != nil || !rrcIdle(state.Text()) {
				return measuredNR{}, errors.New("备用无线链路正在使用，继续等待")
			}
			return row, nil
		}
	}
	return measuredNR{}, errors.New("当前在线测量未见首选频点，继续使用备用")
}
