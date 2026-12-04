package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const relockQuery = "AT+NRRELOCK?"
const relockPrefix = "AT+NRRELOCK="

type manualRadioLock struct {
	bandLockDTO
	Mobility int `json:"mobility"`
}

func (lock manualRadioLock) command(prefix string) string {
	if lock.Type == 0 {
		return "AT" + prefix + "=0"
	}
	columns := []string{lock.Bands}
	if lock.Type != 3 {
		columns = append(columns, lock.ARFCNs)
		if prefix == "^NRFREQLOCK" {
			columns = append(columns, lock.SCSTypes)
		}
		if lock.Type == 2 {
			columns = append(columns, lock.PCIs)
		}
	}
	cmd := fmt.Sprintf("AT%s=%d,%d,%d", prefix, lock.Type, lock.Mobility, len(splitList(lock.Bands)))
	for _, column := range columns {
		values := splitList(column)
		for i, value := range values {
			n, _ := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 32) // already validated
			values[i] = strconv.FormatUint(n, 10)
		}
		cmd += `,"` + strings.Join(values, ",") + `"`
	}
	return cmd
}

type relockRequest struct {
	NR     manualRadioLock  `json:"nr"`
	LTE    *manualRadioLock `json:"lte"`
	Return *onlineReturn    `json:"return,omitempty"`
}

type nrChannel struct {
	Band  int `json:"band"`
	ARFCN int `json:"arfcn"`
	SCS   int `json:"scs"`
}

func (r relockRequest) channels() ([]nrChannel, error) {
	if r.LTE == nil || r.NR.Type != 1 || r.NR.Mobility < 0 || r.NR.Mobility > 1 || r.LTE.Mobility < 0 || r.LTE.Mobility > 1 {
		return nil, errors.New("锁频类型或移动性设置无效")
	}
	if err := r.LTE.validate("LTE", lteBandARFCN, 503); err != nil {
		return nil, err
	}
	if err := r.NR.validate("NR", nrBandARFCN, 1007); err != nil {
		return nil, err
	}
	bands, freqs, spacings := splitList(r.NR.Bands), splitList(r.NR.ARFCNs), splitList(r.NR.SCSTypes)
	if len(spacings) != len(bands) {
		return nil, errors.New("每个 NR 频点都需要子载波间隔")
	}
	channels := make([]nrChannel, 0, len(bands))
	for i := range bands {
		b, _ := strconv.Atoi(bands[i])
		f, err := strconv.Atoi(freqs[i])
		if err != nil || f > 3279165 {
			return nil, errors.New("NR ARFCN 超出范围")
		}
		spacing, _ := strconv.Atoi(spacings[i])
		channels = append(channels, nrChannel{b, f, spacing})
	}
	return channels, nil
}

type measuredNR struct {
	nrChannel
	PCI  int      `json:"pci"`
	RSRP int      `json:"rsrp"`
	RSRQ *float64 `json:"rsrq,omitempty"`
	SINR *float64 `json:"sinr,omitempty"`
}

// B025 reports kHz and a trailing ARFCN. Older responses can contain just the channel.
func nrChannelKHz(n int) int {
	if n < 600000 {
		return n * 5
	}
	if n < 2016667 {
		return 3000000 + (n-600000)*15
	}
	return 24250080 + (n-2016667)*60
}

func signalMetric(raw string, scale float64, low, high float64) *float64 {
	n, err := strconv.Atoi(raw)
	value := float64(n) * scale
	if err != nil || n == 99 || value < low || value > high {
		return nil
	}
	return &value
}

func strongerNR(a, b measuredNR) bool {
	value := func(metric *float64) float64 {
		if metric == nil {
			return math.Inf(-1)
		}
		return *metric
	}
	if a.RSRP != b.RSRP {
		return a.RSRP > b.RSRP
	}
	if value(a.SINR) != value(b.SINR) {
		return value(a.SINR) > value(b.SINR)
	}
	if value(a.RSRQ) != value(b.RSRQ) {
		return value(a.RSRQ) > value(b.RSRQ)
	}
	if a.ARFCN != b.ARFCN {
		return a.ARFCN < b.ARFCN
	}
	if a.SCS != b.SCS {
		return a.SCS < b.SCS
	}
	if a.Band != b.Band {
		return a.Band < b.Band
	}
	return a.PCI < b.PCI
}

func rankedScanCells(lines []string, channels []nrChannel, plmn string) []measuredNR {
	type identity struct {
		nrChannel
		pci int
	}
	seen := make(map[identity]measuredNR)
	for _, line := range lines {
		body, ok := strings.CutPrefix(strings.TrimSpace(line), "^CELLSCAN:")
		if !ok {
			continue
		}
		fields, err := csv.NewReader(strings.NewReader(strings.TrimSpace(body))).Read()
		if err != nil || len(fields) < 14 || fields[0] != "3" || fields[1] != plmn {
			continue
		}
		band, e1 := strconv.ParseUint(fields[4], 16, 16)
		pci, e2 := strconv.Atoi(fields[3])
		scs, e3 := strconv.Atoi(fields[10])
		rsrp, e4 := strconv.Atoi(fields[11])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || pci < 0 || pci > 1007 || rsrp < -156 || rsrp > -31 {
			continue
		}
		hasARFCN := len(fields) > 15 && fields[15] != ""
		channelField := fields[2]
		if hasARFCN {
			channelField = fields[15]
		}
		frequency, err := strconv.Atoi(channelField)
		if err != nil {
			continue
		}
		for _, ch := range channels {
			if int(band) != ch.Band || scs != ch.SCS || (frequency != ch.ARFCN && (hasARFCN || frequency != nrChannelKHz(ch.ARFCN))) {
				continue
			}
			row := measuredNR{ch, pci, rsrp, signalMetric(fields[12], 0.5, -43, 20), signalMetric(fields[13], 0.5, -23, 50)}
			key := identity{ch, pci}
			if previous, ok := seen[key]; !ok || strongerNR(row, previous) {
				seen[key] = row
			}
		}
	}
	rows := make([]measuredNR, 0, len(seen))
	for _, row := range seen {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return strongerNR(rows[i], rows[j]) })
	return rows
}

var plmnDigits = regexp.MustCompile(`^[0-9]{5,6}$`)

func servingFields(raw string) []string {
	for _, line := range strings.Split(raw, "\n") {
		if body, ok := strings.CutPrefix(strings.TrimSpace(line), "^MONSC:"); ok {
			fields := strings.Split(strings.TrimSpace(body), ",")
			if len(fields) >= 3 && (fields[0] == "NR" || fields[0] == "LTE") && len(fields[1]) == 3 && plmnDigits.MatchString(fields[1]+fields[2]) {
				return fields
			}
		}
	}
	return nil
}

func (q *qmodemBackend) servingOperator(ctx context.Context) (string, error) {
	if r, e := q.scanAT(ctx, "AT^MONSC"); e == nil {
		if f := servingFields(r.Text()); f != nil {
			return f[1] + f[2], nil
		}
	}
	if r, e := q.scanAT(ctx, "AT+COPS?"); e == nil {
		for _, line := range r.Lines {
			if body, ok := strings.CutPrefix(line, "+COPS:"); ok {
				f, e := csv.NewReader(strings.NewReader(strings.TrimSpace(body))).Read()
				if e == nil && len(f) >= 3 && f[1] == "2" && plmnDigits.MatchString(f[2]) {
					return f[2], nil
				}
			}
		}
	}
	return "", errors.New("无法读取当前注册运营商，未开始重选")
}

func (q *qmodemBackend) confirmCell(ctx context.Context, plmn string, target measuredNR) (measuredNR, error) {
	return q.confirmServing(ctx, plmn, target, true)
}

func (q *qmodemBackend) confirmServing(ctx context.Context, plmn string, target measuredNR, matchPCI bool) (measuredNR, error) {
	wait := q.scanWait
	if wait == nil {
		wait = sleepCtx
	}
	const needed = 2
	matches := 0
	previousPCI := -1
	for i := 0; i < 12; i++ {
		r, e := q.scanAT(ctx, "AT^MONSC")
		f := servingFields(r.Text())
		if e == nil && len(f) >= 11 && f[0] == "NR" && f[1]+f[2] == plmn {
			freq, e1 := strconv.Atoi(f[3])
			scs, e2 := strconv.Atoi(f[4])
			pci, e3 := strconv.ParseUint(f[6], 16, 16)
			power, e4 := strconv.Atoi(f[8])
			if e1 == nil && e2 == nil && e3 == nil && e4 == nil && freq == target.ARFCN && scs == target.SCS && pci <= 1007 && (!matchPCI || int(pci) == target.PCI) && power >= -156 && power <= -31 {
				if int(pci) != previousPCI {
					matches = 0
					previousPCI = int(pci)
				}
				matches++
				if matches >= needed {
					return measuredNR{target.nrChannel, int(pci), power, signalMetric(f[9], 1, -43, 20), signalMetric(f[10], 1, -23, 50)}, nil
				}
			} else {
				matches = 0
			}
		} else {
			matches = 0
		}
		if !wait(ctx, 2*time.Second) {
			return measuredNR{}, ctx.Err()
		}
	}
	return measuredNR{}, fmt.Errorf("模组未确认驻留频点 %d、PCI %d", target.ARFCN, target.PCI)
}

func (q *qmodemBackend) checkLock(ctx context.Context, prefix, expected string) error {
	reply, err := q.scanAT(ctx, "AT"+prefix+"?")
	if err != nil {
		return err
	}
	actual, _, err := scanLockCommand(prefix, reply.Text())
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("%s 锁定设置回读不一致", prefix)
	}
	return nil
}

type relockStatus struct {
	ID        int64        `json:"id"`
	Phase     string       `json:"phase"`
	Message   string       `json:"message,omitempty"`
	Cells     []measuredNR `json:"cells,omitempty"`
	Serving   *measuredNR  `json:"serving,omitempty"`
	Attempted bool         `json:"attempted,omitempty"`
}

func (s *WSServer) handleRelock(command string) *atCommandResponse {
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	status := func() *atCommandResponse {
		value := s.relock
		if value.Phase == "" {
			value.Phase = "idle"
		}
		raw, _ := json.Marshal(value)
		return ptr(okResponse("+NRRELOCK: " + string(raw) + "\r\nOK"))
	}
	if command == relockQuery {
		if s.client.q == nil {
			return errResponse("该连接未提供定向重锁")
		}
		return status()
	}
	if s.relock.Phase == "running" {
		return errResponse("正在重新锁定 NR 小区")
	}
	prefix := relockPrefix
	automatic := strings.HasPrefix(command, returnPrefix)
	if automatic {
		prefix = returnPrefix
	}
	if !strings.HasPrefix(command, prefix) {
		return nil
	}
	if s.client.q == nil {
		return errResponse("该连接未提供定向重锁")
	}
	if s.scan.running {
		return errResponse("正在扫频，请等待结束")
	}
	var req relockRequest
	if json.Unmarshal([]byte(strings.TrimPrefix(command, prefix)), &req) != nil || automatic != (req.Return != nil) {
		return errResponse("无法读取锁频设置")
	}
	if automatic {
		req.LTE = &manualRadioLock{}
	}
	channels, err := req.channels()
	if err != nil {
		return errResponse(err.Error())
	}
	if automatic && (len(channels) != 1 || req.NR.Mobility != 1 || !req.Return.valid()) {
		return errResponse("在线回切参数无效")
	}
	id := time.Now().UnixMilli()
	s.relock = relockStatus{ID: id, Phase: "running"}
	go s.runRelock(id, req, channels)
	return status()
}

func (s *WSServer) runRelock(id int64, req relockRequest, channels []nrChannel) {
	done := s.client.beginLongCommand()
	defer done()
	s.client.cmdMu.Lock()
	defer s.client.cmdMu.Unlock()
	result := relockStatus{Phase: "error", Message: "重锁中断，请检查实际驻留和拨号"}
	defer func() {
		if r := recover(); r != nil {
			s.log.Errorf("重锁异常：%v", r)
		}
		result.ID = id
		s.scan.mu.Lock()
		s.relock = result
		s.scan.mu.Unlock()
	}()
	timeout := s.scanTimeout
	if timeout <= 0 || timeout > defaultScanTimeout {
		timeout = defaultScanTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+150*time.Second)
	defer cancel()
	finished, err := s.client.q.relockNR(ctx, req, channels, timeout)
	if err != nil {
		finished.Phase = "error"
		finished.Message = err.Error()
	} else {
		finished.Phase = "done"
	}
	result = finished
}

func (q *qmodemBackend) relockNR(ctx context.Context, req relockRequest, channels []nrChannel, timeout time.Duration) (result relockStatus, resultErr error) {
	if err := q.resolve(ctx); err != nil {
		return result, err
	}
	release, err := q.lease(ctx, 300)
	if err != nil {
		return result, err
	}
	defer release()
	plmn, err := q.servingOperator(ctx)
	if err != nil {
		return result, err
	}
	var beforeChange func() error
	if req.Return != nil {
		beforeChange = func() error {
			row, e := q.confirmOnlineNeighbor(ctx, req, channels[0], plmn)
			if e == nil {
				result.Cells = []measuredNR{row}
			}
			return e
		}
	}
	restore, err := q.prepareRadio(ctx, timeout+100*time.Second, req.Return == nil, beforeChange)
	if err != nil {
		return result, err
	}
	result.Attempted = true
	committed := false
	defer func() {
		if !committed {
			if restoreErr := restore(); restoreErr != nil {
				resultErr = fmt.Errorf("%v。网络恢复待重试：%w", resultErr, restoreErr)
			} else if resultErr != nil {
				resultErr = fmt.Errorf("%w。已恢复原锁频和拨号", resultErr)
			}
		}
	}()

	if req.Return == nil {
		cmd := fmt.Sprintf(`AT^CELLSCAN=3,"%s"`, plmn)
		if len(channels) == 1 {
			cmd += fmt.Sprintf(",%d,,,%d", channels[0].ARFCN, channels[0].SCS)
		}
		scan, err := q.collectScan(ctx, cmd, timeout, func(string) {})
		if err != nil {
			return result, err
		}
		if !scan.OK() || scan.HasError() {
			return result, errors.New("模组未完成定向扫描")
		}
		result.Cells = rankedScanCells(scan.Lines, channels, plmn)
		if len(result.Cells) == 0 {
			return result, errors.New("所选频点未测到当前运营商的有效 NR 小区")
		}
	}
	target := result.Cells[0]

	path := q.journalPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		return result, err
	}
	var original scanSession
	if err = json.Unmarshal(raw, &original); err != nil {
		return result, err
	}
	requestedLTE := req.LTE.command("^LTEFREQLOCK")
	if req.Return != nil {
		requestedLTE = original.LTE
	}
	requestedNR := req.NR.command("^NRFREQLOCK")
	// Mark every restriction that can now change, including a previously unlocked radio.
	// The watchdog always keeps the original values even while a target PCI is being tried.
	original.ClearNR = true
	original.ClearLTE = original.ClearLTE || original.LTE != requestedLTE
	if err = writeScanJournal(path, original); err != nil {
		return result, err
	}
	if req.Return == nil {
		trial := original
		trial.NR = fmt.Sprintf(`AT^NRFREQLOCK=2,0,1,"%d","%d","%d","%d"`, target.Band, target.ARFCN, target.SCS, target.PCI)
		trial.LTE = requestedLTE
		// Keep data down throughout manual selection; restore it once under the final profile.
		trial.Autodial, trial.Active = "AT^SETAUTODIAL=0", nil
		if err = q.applyScanNetwork(ctx, trial); err != nil {
			return result, err
		}
		if err = q.checkLock(ctx, "^NRFREQLOCK", trial.NR); err != nil {
			return result, err
		}
		if _, err = q.confirmCell(ctx, plmn, target); err != nil {
			return result, err
		}
	}
	// MT5700M-CN AT manual 13.13.2: apply the saved NR lock with a subsequent
	// RF off/on cycle. A successful query alone can still describe a staged lock.
	for _, command := range []string{requestedNR, "AT+CFUN=0", "AT+CFUN=1"} {
		if _, err = q.scanAT(ctx, command); err != nil {
			return result, err
		}
	}
	if err = q.checkLock(ctx, "^NRFREQLOCK", requestedNR); err != nil {
		return result, err
	}
	if err = q.checkLock(ctx, "^LTEFREQLOCK", requestedLTE); err != nil {
		return result, err
	}
	if err = q.resumeScanData(ctx, original); err != nil {
		return result, err
	}
	current, err := q.confirmServing(ctx, plmn, target, req.Return == nil)
	if err != nil {
		return result, err
	}
	if err = os.Remove(path); err != nil {
		return result, err
	}
	committed = true
	result.Serving = &current
	return result, nil
}
