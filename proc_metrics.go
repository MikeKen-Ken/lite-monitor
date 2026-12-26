package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

type DetailKind int

const (
	DetailNone DetailKind = iota
	DetailCPU
	DetailGPU
	DetailMem
	DetailNet
)

type ProcEntry struct {
	Name      string
	Count     int
	CPUPct    float64
	GPUPct    int
	MemBytes  uint64
	SamplePID uint32
}

type rawProcInfo struct {
	PID        uint32
	Name       string
	CreateTime int64
	KernelUser int64
	MemBytes   uint64
}

// Exact layout of nvmlProcessUtilizationSample_t on Windows amd64 (32 bytes).
type nvmlProcessUtilizationSample struct {
	Pid       uint32
	_         uint32
	TimeStamp uint64
	SmUtil    uint32
	MemUtil   uint32
	EncUtil   uint32
	DecUtil   uint32
}

const (
	systemProcessInformation   = 5
	statusInfoLengthMismatch   = 0xC0000004
	nvmlErrorInsufficientSize  = 7
	minProcBufSize             = 512 * 1024
	maxProcBufSize             = 32 * 1024 * 1024
)

var (
	modNtdll                      = syscall.NewLazyDLL("ntdll.dll")
	procNtQuerySystemInformation  = modNtdll.NewProc("NtQuerySystemInformation")
)

func (k DetailKind) Title(limit int) string {
	if limit <= 0 {
		switch k {
		case DetailCPU:
			return "CPU 占用排行"
		case DetailGPU:
			return "GPU 占用排行"
		case DetailMem:
			return "内存占用排行"
		case DetailNet:
			return "网络活动排行"
		default:
			return "进程占用"
		}
	}
	switch k {
	case DetailCPU:
		return fmt.Sprintf("CPU 占用 Top %d", limit)
	case DetailGPU:
		return fmt.Sprintf("GPU 占用 Top %d", limit)
	case DetailMem:
		return fmt.Sprintf("内存占用 Top %d", limit)
	case DetailNet:
		return fmt.Sprintf("网络活动 Top %d", limit)
	default:
		return "进程占用"
	}
}

func NormalizeProcName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "System"
	}
	if len(s) > 4 && strings.EqualFold(s[len(s)-4:], ".exe") {
		s = s[:len(s)-4]
	}
	return s
}

func FormatProcDisplayName(name string, count int) string {
	if count > 1 {
		return fmt.Sprintf("%s (%d)", name, count)
	}
	return name
}

func FormatProcMem(bytes uint64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
	)
	f := float64(bytes)
	switch {
	case f < mb:
		return fmt.Sprintf("%.0f KB", f/kb)
	case f < gb:
		return fmt.Sprintf("%.0f MB", f/mb)
	default:
		return fmt.Sprintf("%.2f GB", f/gb)
	}
}

func MemColorARGB(bytes uint64) uint32 {
	const gb = uint64(1024 * 1024 * 1024)
	switch {
	case bytes >= 2*gb:
		return 0xFFFF6B6B // coral red
	case bytes >= gb:
		return 0xFFF7BC73 // warm orange
	default:
		return 0xFFFFFFFF
	}
}

// AggregateProcesses merges processes sharing the same normalized name (case-insensitive),
// filters out zero entries for CPU/GPU, sorts descending by the active metric, and caps at limit.
func AggregateProcesses(items []ProcEntry, kind DetailKind, limit int) []ProcEntry {
	if limit <= 0 {
		limit = 8
	}
	type bucket struct {
		entry ProcEntry
	}
	groups := make(map[string]*bucket, len(items))
	for _, it := range items {
		norm := NormalizeProcName(it.Name)
		key := strings.ToLower(norm)
		cnt := it.Count
		if cnt <= 0 {
			cnt = 1
		}
		b, ok := groups[key]
		if !ok {
			groups[key] = &bucket{entry: ProcEntry{
				Name:      norm,
				Count:     cnt,
				CPUPct:    it.CPUPct,
				GPUPct:    it.GPUPct,
				MemBytes:  it.MemBytes,
				SamplePID: it.SamplePID,
			}}
			continue
		}
		b.entry.Count += cnt
		b.entry.CPUPct += it.CPUPct
		b.entry.GPUPct += it.GPUPct
		b.entry.MemBytes += it.MemBytes
		if b.entry.SamplePID == 0 && it.SamplePID != 0 {
			b.entry.SamplePID = it.SamplePID
		}
	}

	out := make([]ProcEntry, 0, len(groups))
	for _, b := range groups {
		e := b.entry
		if e.CPUPct > 100 {
			e.CPUPct = 100
		}
		if e.GPUPct > 100 {
			e.GPUPct = 100
		}
		switch kind {
		case DetailCPU:
			if e.CPUPct < 0.05 {
				continue
			}
		case DetailGPU:
			if e.GPUPct <= 0 {
				continue
			}
		case DetailMem:
			if e.MemBytes == 0 {
				continue
			}
		}
		out = append(out, e)
	}

	sort.Slice(out, func(i, j int) bool {
		switch kind {
		case DetailCPU:
			if math.Abs(out[i].CPUPct-out[j].CPUPct) > 0.01 {
				return out[i].CPUPct > out[j].CPUPct
			}
		case DetailGPU:
			if out[i].GPUPct != out[j].GPUPct {
				return out[i].GPUPct > out[j].GPUPct
			}
		case DetailMem:
			if out[i].MemBytes != out[j].MemBytes {
				return out[i].MemBytes > out[j].MemBytes
			}
		}
		if out[i].MemBytes != out[j].MemBytes {
			return out[i].MemBytes > out[j].MemBytes
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func decodeUTF16LE(raw []byte) string {
	n := len(raw) / 2
	if n == 0 {
		return ""
	}
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(u))
}

func queryRawProcesses() (map[uint32]rawProcInfo, error) {
	bufSize := minProcBufSize
	for bufSize <= maxProcBufSize {
		buf := make([]byte, bufSize)
		var retLen uint32
		r1, _, _ := procNtQuerySystemInformation.Call(
			systemProcessInformation,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&retLen)),
		)
		status := uint32(r1)
		if status == statusInfoLengthMismatch {
			next := int(retLen) + 64*1024
			if next <= bufSize {
				next = bufSize * 2
			}
			bufSize = next
			continue
		}
		if status != 0 {
			return nil, fmt.Errorf("NtQuerySystemInformation failed: 0x%X", status)
		}

		baseAddr := uintptr(unsafe.Pointer(&buf[0]))
		procs := make(map[uint32]rawProcInfo, 256)
		off := 0
		for {
			if off+152 > len(buf) {
				break
			}
			nextOff := binary.LittleEndian.Uint32(buf[off:])
			wsPrivate := int64(binary.LittleEndian.Uint64(buf[off+8:]))
			createTime := int64(binary.LittleEndian.Uint64(buf[off+32:]))
			userTime := int64(binary.LittleEndian.Uint64(buf[off+40:]))
			kernelTime := int64(binary.LittleEndian.Uint64(buf[off+48:]))
			imgLen := int(binary.LittleEndian.Uint16(buf[off+56:]))
			imgPtr := uintptr(binary.LittleEndian.Uint64(buf[off+64:]))
			pid := uint32(binary.LittleEndian.Uint64(buf[off+80:]))
			wsSize := binary.LittleEndian.Uint64(buf[off+144:])

			if pid != 0 {
				var name string
				if imgLen > 0 && imgPtr >= baseAddr {
					rel := int(imgPtr - baseAddr)
					if rel >= 0 && rel+imgLen <= len(buf) {
						name = decodeUTF16LE(buf[rel : rel+imgLen])
					}
				}
				if name == "" {
					name = "System"
				}
				memBytes := wsSize
				if wsPrivate > 0 {
					memBytes = uint64(wsPrivate)
				}
				procs[pid] = rawProcInfo{
					PID:        pid,
					Name:       name,
					CreateTime: createTime,
					KernelUser: kernelTime + userTime,
					MemBytes:   memBytes,
				}
			}
			if nextOff == 0 {
				break
			}
			off += int(nextOff)
		}
		return procs, nil
	}
	return nil, fmt.Errorf("process buffer exceeded %d bytes", maxProcBufSize)
}

// SampleProcessGPU returns per-PID GPU utilization percentages from NVML (or PDH fallback).
// Thread-safe with Sampler.Close().
func (s *Sampler) SampleProcessGPU() (map[uint32]int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.nvmlReady && s.nvmlGetProcUtil != nil && len(s.nvmlHandles) > 0 {
		out := make(map[uint32]int, 16)
		lastSeen := uint64(time.Now().Add(-3 * time.Second).UnixMicro())
		buf := make([]nvmlProcessUtilizationSample, 128)
		anyOK := false

		for _, dev := range s.nvmlHandles {
			count := uint32(len(buf))
			r1, _, _ := s.nvmlGetProcUtil.Call(
				dev,
				uintptr(unsafe.Pointer(&buf[0])),
				uintptr(unsafe.Pointer(&count)),
				uintptr(lastSeen),
			)
			if r1 == nvmlErrorInsufficientSize && count > 0 && count <= 4096 {
				buf = make([]nvmlProcessUtilizationSample, count+32)
				count = uint32(len(buf))
				r1, _, _ = s.nvmlGetProcUtil.Call(
					dev,
					uintptr(unsafe.Pointer(&buf[0])),
					uintptr(unsafe.Pointer(&count)),
					uintptr(lastSeen),
				)
			}
			if r1 != 0 {
				continue
			}
			anyOK = true

			type pidLatest struct {
				ts   uint64
				util int
			}
			latest := make(map[uint32]pidLatest, int(count))
			for i := uint32(0); i < count && int(i) < len(buf); i++ {
				sm := buf[i]
				if sm.Pid == 0 {
					continue
				}
				u := sm.SmUtil
				if sm.EncUtil > u {
					u = sm.EncUtil
				}
				if sm.DecUtil > u {
					u = sm.DecUtil
				}
				if u > 100 {
					u = 100
				}
				prev, ok := latest[sm.Pid]
				if !ok || sm.TimeStamp >= prev.ts {
					latest[sm.Pid] = pidLatest{ts: sm.TimeStamp, util: int(u)}
				}
			}
			for pid, lv := range latest {
				if lv.util > out[pid] {
					out[pid] = lv.util
				}
			}
		}
		if anyOK {
			return out, true
		}
	}

	// Fallback: dedicated PDH GPU Engine array (if initialized).
	if s.pdhReady && s.procPdhQuery != 0 {
		r1, _, _ := s.pdhCollect.Call(s.procPdhQuery)
		if r1 != 0 {
			return nil, false
		}
		if !s.procPdhPrimed {
			s.procPdhPrimed = true
			return nil, false
		}
		var bufSize, itemCount uint32
		r1, _, _ = s.pdhGetArray.Call(
			s.procPdhCounter,
			pdhFmtDouble,
			uintptr(unsafe.Pointer(&bufSize)),
			uintptr(unsafe.Pointer(&itemCount)),
			0,
		)
		if r1 != pdhMoreData || bufSize == 0 {
			return nil, false
		}
		if uint32(cap(s.procPdhBuf)) < bufSize {
			s.procPdhBuf = make([]byte, bufSize)
		} else {
			s.procPdhBuf = s.procPdhBuf[:bufSize]
		}
		r1, _, _ = s.pdhGetArray.Call(
			s.procPdhCounter,
			pdhFmtDouble,
			uintptr(unsafe.Pointer(&bufSize)),
			uintptr(unsafe.Pointer(&itemCount)),
			uintptr(unsafe.Pointer(&s.procPdhBuf[0])),
		)
		if r1 != 0 || itemCount == 0 {
			return nil, false
		}
		items := unsafe.Slice((*pdhFmtCounterValueItemW)(unsafe.Pointer(&s.procPdhBuf[0])), int(itemCount))
		sums := make(map[uint32]float64, 16)
		for _, it := range items {
			if it.FmtValue.CStatus != pdhCstatusValid && it.FmtValue.CStatus != pdhCstatusNewData {
				continue
			}
			if it.FmtValue.Value <= 0 || it.SzName == nil {
				continue
			}
			name := ptrToStringUTF16(it.SzName)
			pid := parsePDHInstancePID(name)
			if pid > 0 {
				sums[pid] += it.FmtValue.Value
			}
		}
		out := make(map[uint32]int, len(sums))
		for pid, v := range sums {
			pct := int(math.Round(v))
			if pct > 100 {
				pct = 100
			}
			if pct > 0 {
				out[pid] = pct
			}
		}
		return out, true
	}

	return nil, false
}

func ptrToStringUTF16(p *uint16) string {
	if p == nil {
		return ""
	}
	var out []uint16
	for i := 0; i < 512; i++ {
		ch := *(*uint16)(unsafe.Add(unsafe.Pointer(p), uintptr(i)*2))
		if ch == 0 {
			break
		}
		out = append(out, ch)
	}
	return string(utf16.Decode(out))
}

func parsePDHInstancePID(instance string) uint32 {
	idx := strings.Index(instance, "pid_")
	if idx < 0 {
		return 0
	}
	rest := instance[idx+4:]
	end := strings.IndexByte(rest, '_')
	if end <= 0 {
		return 0
	}
	v, err := strconv.ParseUint(rest[:end], 10, 32)
	if err != nil {
		return 0
	}
	return uint32(v)
}

type ProcSampler struct {
	mu      sync.Mutex
	sampler *Sampler
	prevCPU map[uint32]rawProcInfo
	prevAt  time.Time
}

func NewProcSampler(sampler *Sampler) *ProcSampler {
	return &ProcSampler{sampler: sampler}
}

func (ps *ProcSampler) ResetCPU() {
	ps.mu.Lock()
	ps.prevCPU = nil
	ps.prevAt = time.Time{}
	ps.mu.Unlock()
}

func (ps *ProcSampler) SampleTop(kind DetailKind, limit int) ([]ProcEntry, bool) {
	raw, err := queryRawProcesses()
	if err != nil {
		return nil, true
	}

	switch kind {
	case DetailMem:
		items := make([]ProcEntry, 0, len(raw))
		for _, p := range raw {
			items = append(items, ProcEntry{
				Name:      p.Name,
				Count:     1,
				MemBytes:  p.MemBytes,
				SamplePID: p.PID,
			})
		}
		return AggregateProcesses(items, DetailMem, limit), true

	case DetailCPU:
		return ps.sampleCPUTopAt(raw, time.Now(), limit)

	case DetailGPU:
		if ps.sampler == nil {
			return nil, true
		}
		gpuMap, ok := ps.sampler.SampleProcessGPU()
		if !ok {
			return nil, true
		}
		items := make([]ProcEntry, 0, len(gpuMap))
		for pid, pct := range gpuMap {
			if pct <= 0 {
				continue
			}
			name := fmt.Sprintf("PID %d", pid)
			var mem uint64
			if p, exists := raw[pid]; exists {
				name = p.Name
				mem = p.MemBytes
			}
			items = append(items, ProcEntry{
				Name:      name,
				Count:     1,
				GPUPct:    pct,
				MemBytes:  mem,
				SamplePID: pid,
			})
		}
		return AggregateProcesses(items, DetailGPU, limit), true
	}

	return nil, true
}

func (ps *ProcSampler) sampleCPUTopAt(raw map[uint32]rawProcInfo, now time.Time, limit int) ([]ProcEntry, bool) {
	ps.mu.Lock()
	prev := ps.prevCPU
	prevAt := ps.prevAt
	ps.prevCPU = raw
	ps.prevAt = now
	ps.mu.Unlock()

	if prev == nil || prevAt.IsZero() || isSleepGapOrClockJump(prevAt, now) {
		return nil, false
	}
	dtTicks := float64(now.Sub(prevAt).Nanoseconds()/100) * float64(runtime.NumCPU())
	if dtTicks <= 0 {
		return nil, false
	}
	items := make([]ProcEntry, 0, len(raw))
	for pid, cur := range raw {
		old, ok := prev[pid]
		if !ok || old.CreateTime != cur.CreateTime {
			continue
		}
		delta := cur.KernelUser - old.KernelUser
		if delta <= 0 {
			continue
		}
		pct := float64(delta) * 100.0 / dtTicks
		if pct > 100 {
			pct = 100
		}
		items = append(items, ProcEntry{
			Name:      cur.Name,
			Count:     1,
			CPUPct:    pct,
			MemBytes:  cur.MemBytes,
			SamplePID: cur.PID,
		})
	}
	return AggregateProcesses(items, DetailCPU, limit), true
}
