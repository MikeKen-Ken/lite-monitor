package main

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const maxHistoryPoints = 30

type Metrics struct {
	CPU           int
	GPU           int // -1 when unavailable
	Mem           int
	UpBps         uint64
	DownBps       uint64
	MemUsedBytes  uint64
	MemTotalBytes uint64
	GPUTempC      int // -1 when unavailable
	GPUVramUsed   uint64
	GPUVramTotal  uint64
	GPUName       string
}

type HistorySnapshot struct {
	CPU     []int
	GPU     []int
	Mem     []int
	UpBps   []uint64
	DownBps []uint64
}

type histPoint struct {
	cpu     int
	gpu     int
	mem     int
	upBps   uint64
	downBps uint64
}

type fileTime struct {
	LowDateTime  uint32
	HighDateTime uint32
}

func (ft fileTime) uint64() uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

type memoryStatusEx struct {
	DwLength                uint32
	DwMemoryLoad            uint32
	UllTotalPhys            uint64
	UllAvailPhys            uint64
	UllTotalPageFile        uint64
	UllAvailPageFile        uint64
	UllTotalVirtual         uint64
	UllAvailVirtual         uint64
	UllAvailExtendedVirtual uint64
}

type nvmlUtilization struct {
	GPU    uint32
	Memory uint32
}

type nvmlMemory struct {
	Total uint64
	Free  uint64
	Used  uint64
}

// Exact layout of MIB_IF_ROW2 on Windows amd64 (1352 bytes).
type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               [16]byte
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 [16]byte
	ConnectionType              uint32
	_                           uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

type mibIfTable2 struct {
	NumEntries uint32
	_          uint32
	Table      [1]mibIfRow2
}

type pdhFmtCounterValue struct {
	CStatus uint32
	_       uint32
	Value   float64
}

type pdhFmtCounterValueItemW struct {
	SzName   *uint16
	FmtValue pdhFmtCounterValue
}

const (
	ifOperStatusUp    = 1
	ifTypeSoftwareLo  = 24
	ifFlagHardware    = 0x01
	ifFlagFilter      = 0x02
	pdhFmtDouble      = 0x00000200
	pdhMoreData       = 0x800007D2
	pdhCstatusValid   = 0x00000000
	pdhCstatusNewData = 0x00000001
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modIphlpapi = syscall.NewLazyDLL("iphlpapi.dll")

	procGetSystemTimes       = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetIfTable2          = modIphlpapi.NewProc("GetIfTable2")
	procFreeMibTable         = modIphlpapi.NewProc("FreeMibTable")
)

type Sampler struct {
	mu sync.Mutex

	hasPrevCPU bool
	prevIdle   uint64
	prevKernel uint64
	prevUser   uint64
	prevCPUAt  time.Time

	hasPrevNet    bool
	prevNetByLUID map[uint64][2]uint64
	prevNetAt     time.Time

	nvmlEverReady   bool
	nvmlReady       bool
	nvmlFailStreak  int
	nvmlLastReinit  time.Time
	nvmlDLL         *syscall.DLL
	nvmlInit        *syscall.Proc
	nvmlShut        *syscall.Proc
	nvmlGetCnt      *syscall.Proc
	nvmlGetHdl      *syscall.Proc
	nvmlGetUtil     *syscall.Proc
	nvmlGetEncUtil  *syscall.Proc
	nvmlGetDecUtil  *syscall.Proc
	nvmlGetProcUtil *syscall.Proc
	nvmlGetTemp     *syscall.Proc
	nvmlGetMemInfo  *syscall.Proc
	nvmlGetName     *syscall.Proc
	nvmlHandles     []uintptr
	nvmlNames       []string

	hist     [maxHistoryPoints]histPoint
	histHead int
	histLen  int

	pdhReady      bool
	pdhDLL        *syscall.DLL
	pdhOpenQuery  *syscall.Proc
	pdhAddCounter *syscall.Proc
	pdhCollect    *syscall.Proc
	pdhGetArray   *syscall.Proc
	pdhCloseQuery *syscall.Proc
	pdhQuery      uintptr
	pdhCounter    uintptr
	pdhPrimed     bool
	pdhBuf        []byte

	procPdhQuery   uintptr
	procPdhCounter uintptr
	procPdhPrimed  bool
	procPdhBuf     []byte

	cpuPDHReady   bool
	cpuPDHDLL     *syscall.DLL
	cpuPDHCollect *syscall.Proc
	cpuPDHGetFmt  *syscall.Proc
	cpuPDHClose   *syscall.Proc
	cpuPDHQuery   uintptr
	cpuPDHCounter uintptr
	cpuPDHPrimed  bool

	ActiveNICs int
	CPUSource  string
	GPUSource  string
}

func NewSampler() *Sampler {
	s := &Sampler{CPUSource: "getsystemtimes", GPUSource: "none"}
	if s.initCPUPDH() {
		s.CPUSource = "pdh-utility"
	}
	if s.initNVML() {
		s.GPUSource = "nvml"
	} else if s.initPDHGPU() {
		s.GPUSource = "pdh"
	}
	return s
}

func (s *Sampler) initNVML() bool {
	dll, err := syscall.LoadDLL("nvml.dll")
	if err != nil {
		return false
	}
	initProc, err := dll.FindProc("nvmlInit_v2")
	if err != nil {
		_ = dll.Release()
		return false
	}
	shutProc, err := dll.FindProc("nvmlShutdown")
	if err != nil {
		_ = dll.Release()
		return false
	}
	cntProc, err := dll.FindProc("nvmlDeviceGetCount_v2")
	if err != nil {
		_ = dll.Release()
		return false
	}
	hdlProc, err := dll.FindProc("nvmlDeviceGetHandleByIndex_v2")
	if err != nil {
		_ = dll.Release()
		return false
	}
	utilProc, err := dll.FindProc("nvmlDeviceGetUtilizationRates")
	if err != nil {
		_ = dll.Release()
		return false
	}

	r1, _, _ := initProc.Call()
	if r1 != 0 {
		_ = dll.Release()
		return false
	}

	var count uint32
	r1, _, _ = cntProc.Call(uintptr(unsafe.Pointer(&count)))
	if r1 != 0 || count == 0 {
		_, _, _ = shutProc.Call()
		_ = dll.Release()
		return false
	}

	handles := make([]uintptr, 0, count)
	for i := uint32(0); i < count; i++ {
		var h uintptr
		r1, _, _ = hdlProc.Call(uintptr(i), uintptr(unsafe.Pointer(&h)))
		if r1 == 0 && h != 0 {
			handles = append(handles, h)
		}
	}
	if len(handles) == 0 {
		_, _, _ = shutProc.Call()
		_ = dll.Release()
		return false
	}

	s.nvmlEverReady = true
	s.nvmlReady = true
	s.nvmlFailStreak = 0
	s.nvmlDLL = dll
	s.nvmlInit = initProc
	s.nvmlShut = shutProc
	s.nvmlGetCnt = cntProc
	s.nvmlGetHdl = hdlProc
	s.nvmlGetUtil = utilProc
	if encProc, err := dll.FindProc("nvmlDeviceGetEncoderUtilization"); err == nil {
		s.nvmlGetEncUtil = encProc
	}
	if decProc, err := dll.FindProc("nvmlDeviceGetDecoderUtilization"); err == nil {
		s.nvmlGetDecUtil = decProc
	}
	if procUtil, err := dll.FindProc("nvmlDeviceGetProcessUtilization"); err == nil {
		s.nvmlGetProcUtil = procUtil
	}
	if tempProc, err := dll.FindProc("nvmlDeviceGetTemperature"); err == nil {
		s.nvmlGetTemp = tempProc
	}
	if memProc, err := dll.FindProc("nvmlDeviceGetMemoryInfo"); err == nil {
		s.nvmlGetMemInfo = memProc
	}
	if nameProc, err := dll.FindProc("nvmlDeviceGetName"); err == nil {
		s.nvmlGetName = nameProc
	}
	s.nvmlHandles = handles
	s.nvmlNames = make([]string, len(handles))
	if s.nvmlGetName != nil {
		var buf [96]byte
		for i, h := range handles {
			buf[0] = 0
			r1, _, _ := s.nvmlGetName.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			if r1 == 0 {
				n := 0
				for n < len(buf) && buf[n] != 0 {
					n++
				}
				s.nvmlNames[i] = shortenGPUName(string(buf[:n]))
			}
		}
	}
	return true
}

func shortenGPUName(name string) string {
	s := strings.TrimSpace(name)
	prefixes := []string{
		"NVIDIA GeForce ",
		"NVIDIA ",
		"AMD Radeon ",
		"AMD ",
		"Intel(R) ",
		"Intel ",
	}
	for _, p := range prefixes {
		if len(s) > len(p) && strings.EqualFold(s[:len(p)], p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return s
}

func (s *Sampler) initCPUPDH() bool {
	dll, err := syscall.LoadDLL("pdh.dll")
	if err != nil {
		return false
	}
	openP, err1 := dll.FindProc("PdhOpenQueryW")
	addP, err2 := dll.FindProc("PdhAddEnglishCounterW")
	colP, err3 := dll.FindProc("PdhCollectQueryData")
	fmtP, err4 := dll.FindProc("PdhGetFormattedCounterValue")
	clsP, err5 := dll.FindProc("PdhCloseQuery")
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
		_ = dll.Release()
		return false
	}

	var query uintptr
	r1, _, _ := openP.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if r1 != 0 {
		_ = dll.Release()
		return false
	}
	pathPtr, err := syscall.UTF16PtrFromString(`\Processor Information(_Total)\% Processor Utility`)
	if err != nil {
		_, _, _ = clsP.Call(query)
		_ = dll.Release()
		return false
	}
	var counter uintptr
	r1, _, _ = addP.Call(query, uintptr(unsafe.Pointer(pathPtr)), 0, uintptr(unsafe.Pointer(&counter)))
	if r1 != 0 {
		_, _, _ = clsP.Call(query)
		_ = dll.Release()
		return false
	}

	// Prime the rate counter once so the next sample produces a valid value.
	r1, _, _ = colP.Call(query)
	s.cpuPDHPrimed = (r1 == 0)
	s.cpuPDHReady = true
	s.cpuPDHDLL = dll
	s.cpuPDHCollect = colP
	s.cpuPDHGetFmt = fmtP
	s.cpuPDHClose = clsP
	s.cpuPDHQuery = query
	s.cpuPDHCounter = counter
	return true
}

func (s *Sampler) initPDHGPU() bool {
	dll, err := syscall.LoadDLL("pdh.dll")
	if err != nil {
		return false
	}
	openP, err1 := dll.FindProc("PdhOpenQueryW")
	addP, err2 := dll.FindProc("PdhAddEnglishCounterW")
	colP, err3 := dll.FindProc("PdhCollectQueryData")
	arrP, err4 := dll.FindProc("PdhGetFormattedCounterArrayW")
	clsP, err5 := dll.FindProc("PdhCloseQuery")
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
		_ = dll.Release()
		return false
	}

	var query uintptr
	r1, _, _ := openP.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if r1 != 0 {
		_ = dll.Release()
		return false
	}
	pathPtr, err := syscall.UTF16PtrFromString(`\GPU Engine(*)\Utilization Percentage`)
	if err != nil {
		_, _, _ = clsP.Call(query)
		_ = dll.Release()
		return false
	}
	var counter uintptr
	r1, _, _ = addP.Call(query, uintptr(unsafe.Pointer(pathPtr)), 0, uintptr(unsafe.Pointer(&counter)))
	if r1 != 0 {
		_, _, _ = clsP.Call(query)
		_ = dll.Release()
		return false
	}

	// Prime the counter once; rate counters need two samples.
	r1, _, _ = colP.Call(query)
	s.pdhPrimed = (r1 == 0)

	// Open a dedicated PDH query for SampleProcessGPU so it never steals
	// rate counter deltas from sampleGPU().
	var procQuery, procCounter uintptr
	var procPrimed bool
	if r2, _, _ := openP.Call(0, 0, uintptr(unsafe.Pointer(&procQuery))); r2 == 0 && procQuery != 0 {
		if r3, _, _ := addP.Call(procQuery, uintptr(unsafe.Pointer(pathPtr)), 0, uintptr(unsafe.Pointer(&procCounter))); r3 == 0 && procCounter != 0 {
			r4, _, _ := colP.Call(procQuery)
			procPrimed = (r4 == 0)
		} else {
			_, _, _ = clsP.Call(procQuery)
			procQuery = 0
			procCounter = 0
		}
	}

	s.pdhReady = true
	s.pdhDLL = dll
	s.pdhOpenQuery = openP
	s.pdhAddCounter = addP
	s.pdhCollect = colP
	s.pdhGetArray = arrP
	s.pdhCloseQuery = clsP
	s.pdhQuery = query
	s.pdhCounter = counter
	s.procPdhQuery = procQuery
	s.procPdhCounter = procCounter
	s.procPdhPrimed = procPrimed
	return true
}

func (s *Sampler) closeNVMLLocked() {
	if !s.nvmlReady {
		return
	}
	if s.nvmlShut != nil {
		_, _, _ = s.nvmlShut.Call()
	}
	if s.nvmlDLL != nil {
		_ = s.nvmlDLL.Release()
	}
	s.nvmlReady = false
	s.nvmlDLL = nil
	s.nvmlInit = nil
	s.nvmlShut = nil
	s.nvmlGetCnt = nil
	s.nvmlGetHdl = nil
	s.nvmlGetUtil = nil
	s.nvmlHandles = nil
	s.nvmlNames = nil
	s.nvmlGetTemp = nil
	s.nvmlGetMemInfo = nil
	s.nvmlGetName = nil
	s.nvmlGetProcUtil = nil
	s.nvmlGetEncUtil = nil
	s.nvmlGetDecUtil = nil
}

func (s *Sampler) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closeNVMLLocked()
	s.nvmlEverReady = false
	s.nvmlFailStreak = 0
	if s.cpuPDHReady {
		if s.cpuPDHClose != nil && s.cpuPDHQuery != 0 {
			_, _, _ = s.cpuPDHClose.Call(s.cpuPDHQuery)
		}
		if s.cpuPDHDLL != nil {
			_ = s.cpuPDHDLL.Release()
		}
		s.cpuPDHReady = false
		s.cpuPDHQuery = 0
		s.cpuPDHCounter = 0
		s.cpuPDHPrimed = false
	}
	if s.pdhReady {
		if s.pdhCloseQuery != nil && s.pdhQuery != 0 {
			_, _, _ = s.pdhCloseQuery.Call(s.pdhQuery)
		}
		if s.pdhCloseQuery != nil && s.procPdhQuery != 0 {
			_, _, _ = s.pdhCloseQuery.Call(s.procPdhQuery)
		}
		if s.pdhDLL != nil {
			_ = s.pdhDLL.Release()
		}
		s.pdhReady = false
		s.pdhQuery = 0
		s.pdhCounter = 0
		s.pdhPrimed = false
		s.pdhBuf = nil
		s.procPdhQuery = 0
		s.procPdhCounter = 0
		s.procPdhPrimed = false
		s.procPdhBuf = nil
	}
}

func (s *Sampler) Sample() Metrics {
	s.mu.Lock()
	defer s.mu.Unlock()

	cpu := s.sampleCPU()
	mem, memUsed, memTotal := sampleMemory()
	gpu, gpuTemp, vramUsed, vramTotal, gpuName := s.sampleGPU()
	up, down := s.sampleNetwork()
	m := Metrics{
		CPU:           cpu,
		GPU:           gpu,
		Mem:           mem,
		UpBps:         up,
		DownBps:       down,
		MemUsedBytes:  memUsed,
		MemTotalBytes: memTotal,
		GPUTempC:      gpuTemp,
		GPUVramUsed:   vramUsed,
		GPUVramTotal:  vramTotal,
		GPUName:       gpuName,
	}
	s.recordHistory(m)
	return m
}

func (s *Sampler) recordHistory(m Metrics) {
	s.hist[s.histHead] = histPoint{
		cpu:     m.CPU,
		gpu:     m.GPU,
		mem:     m.Mem,
		upBps:   m.UpBps,
		downBps: m.DownBps,
	}
	s.histHead = (s.histHead + 1) % maxHistoryPoints
	if s.histLen < maxHistoryPoints {
		s.histLen++
	}
}

// History returns a thread-safe snapshot of up to 30 recent samples ordered oldest -> newest.
func (s *Sampler) History() HistorySnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := s.histLen
	if n == 0 {
		return HistorySnapshot{}
	}
	snap := HistorySnapshot{
		CPU:     make([]int, n),
		GPU:     make([]int, n),
		Mem:     make([]int, n),
		UpBps:   make([]uint64, n),
		DownBps: make([]uint64, n),
	}
	start := (s.histHead - n + maxHistoryPoints) % maxHistoryPoints
	for i := 0; i < n; i++ {
		p := s.hist[(start+i)%maxHistoryPoints]
		snap.CPU[i] = p.cpu
		snap.GPU[i] = p.gpu
		snap.Mem[i] = p.mem
		snap.UpBps[i] = p.upBps
		snap.DownBps[i] = p.downBps
	}
	return snap
}

func (s *Sampler) sampleCPU() int {
	return s.sampleCPUAt(time.Now())
}

func (s *Sampler) sampleCPUAt(now time.Time) int {
	wakeReset := !s.prevCPUAt.IsZero() && isSleepGapOrClockJump(s.prevCPUAt, now)
	s.prevCPUAt = now

	// Always keep GetSystemTimes warm as a lightweight fallback.
	fallbackPct := 0
	hasFallback := false
	var idle, kernel, user fileTime
	r1, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r1 != 0 {
		i := idle.uint64()
		k := kernel.uint64()
		u := user.uint64()
		if !s.hasPrevCPU || wakeReset {
			s.hasPrevCPU = true
			s.prevIdle, s.prevKernel, s.prevUser = i, k, u
		} else {
			var dIdle, dKernel, dUser uint64
			if i >= s.prevIdle {
				dIdle = i - s.prevIdle
			}
			if k >= s.prevKernel {
				dKernel = k - s.prevKernel
			}
			if u >= s.prevUser {
				dUser = u - s.prevUser
			}
			s.prevIdle, s.prevKernel, s.prevUser = i, k, u
			total := dKernel + dUser
			if total > 0 {
				var busy uint64
				if total > dIdle {
					busy = total - dIdle
				}
				fallbackPct = int(math.Round(float64(busy) * 100.0 / float64(total)))
				if fallbackPct < 0 {
					fallbackPct = 0
				} else if fallbackPct > 100 {
					fallbackPct = 100
				}
				hasFallback = true
			}
		}
	}

	// Primary: Win11 Task Manager's % Processor Utility (includes Turbo Boost scaling).
	if s.cpuPDHReady {
		if wakeReset {
			// Invalidate pre-sleep PDH rate baseline even if the immediate collect fails.
			s.cpuPDHPrimed = false
		}
		if rc, _, _ := s.cpuPDHCollect.Call(s.cpuPDHQuery); rc == 0 {
			if !s.cpuPDHPrimed {
				s.cpuPDHPrimed = true
			} else {
				var val pdhFmtCounterValue
				rc2, _, _ := s.cpuPDHGetFmt.Call(
					s.cpuPDHCounter,
					pdhFmtDouble,
					0,
					uintptr(unsafe.Pointer(&val)),
				)
				if rc2 == 0 && (val.CStatus == pdhCstatusValid || val.CStatus == pdhCstatusNewData) {
					pct := int(math.Round(val.Value))
					if pct < 0 {
						return 0
					}
					if pct > 100 {
						return 100
					}
					return pct
				}
			}
		}
	}

	if wakeReset {
		return 0
	}
	if hasFallback {
		return fallbackPct
	}
	return 0
}

func sampleMemory() (pct int, usedBytes, totalBytes uint64) {
	var ms memoryStatusEx
	ms.DwLength = uint32(unsafe.Sizeof(ms))
	r1, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r1 == 0 {
		return 0, 0, 0
	}
	pct = int(ms.DwMemoryLoad)
	if pct > 100 {
		pct = 100
	}
	totalBytes = ms.UllTotalPhys
	if ms.UllTotalPhys >= ms.UllAvailPhys {
		usedBytes = ms.UllTotalPhys - ms.UllAvailPhys
	}
	return pct, usedBytes, totalBytes
}

const (
	nvmlReinitThreshold = 3
	nvmlReinitCooldown  = 30 * time.Second
)

func (s *Sampler) sampleNVMLLocked() (pct, tempC int, vramUsed, vramTotal uint64, gpuName string, ok bool) {
	tempC = -1
	if !s.nvmlReady || len(s.nvmlHandles) == 0 {
		return -1, -1, 0, 0, "", false
	}
	maxGPU := -1
	bestIdx := 0
	for i, h := range s.nvmlHandles {
		var util nvmlUtilization
		r1, _, _ := s.nvmlGetUtil.Call(h, uintptr(unsafe.Pointer(&util)))
		if r1 == 0 {
			v := int(util.GPU)
			if s.nvmlGetEncUtil != nil {
				var encUtil, period uint32
				if er, _, _ := s.nvmlGetEncUtil.Call(h, uintptr(unsafe.Pointer(&encUtil)), uintptr(unsafe.Pointer(&period))); er == 0 && int(encUtil) > v {
					v = int(encUtil)
				}
			}
			if s.nvmlGetDecUtil != nil {
				var decUtil, period uint32
				if dr, _, _ := s.nvmlGetDecUtil.Call(h, uintptr(unsafe.Pointer(&decUtil)), uintptr(unsafe.Pointer(&period))); dr == 0 && int(decUtil) > v {
					v = int(decUtil)
				}
			}
			if v > 100 {
				v = 100
			}
			if v > maxGPU {
				maxGPU = v
				bestIdx = i
			}
		}
	}
	if maxGPU < 0 {
		return -1, -1, 0, 0, "", false
	}
	bestHdl := s.nvmlHandles[bestIdx]
	if bestIdx < len(s.nvmlNames) {
		gpuName = s.nvmlNames[bestIdx]
	}
	if s.nvmlGetTemp != nil {
		var temp uint32
		r1, _, _ := s.nvmlGetTemp.Call(bestHdl, 0, uintptr(unsafe.Pointer(&temp)))
		if r1 == 0 {
			tempC = int(temp)
		}
	}
	if s.nvmlGetMemInfo != nil {
		var memInfo nvmlMemory
		r1, _, _ := s.nvmlGetMemInfo.Call(bestHdl, uintptr(unsafe.Pointer(&memInfo)))
		if r1 == 0 {
			vramUsed = memInfo.Used
			vramTotal = memInfo.Total
		}
	}
	return maxGPU, tempC, vramUsed, vramTotal, gpuName, true
}

type pdhGPUInstance struct {
	Name  string
	Value float64
}

// parsePDHGPUEngineBucket strips the per-process "pid_<N>_" prefix from a Windows PDH
// GPU Engine instance name so multiple processes on the same physical engine aggregate
// together while distinct engines (3D, Copy, VideoDecode, VideoEncode) stay separate.
func parsePDHGPUEngineBucket(instance string) string {
	s := strings.TrimSpace(instance)
	if s == "" {
		return "default"
	}
	if strings.HasPrefix(s, "pid_") {
		rest := s[4:]
		if sep := strings.IndexByte(rest, '_'); sep > 0 && sep+1 < len(rest) {
			return rest[sep+1:]
		}
	}
	return s
}

func addPDHGPUInstance(buckets map[string]float64, name string, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return
	}
	buckets[parsePDHGPUEngineBucket(name)] += value
}

func finalizePDHGPUBuckets(buckets map[string]float64) int {
	var maxVal float64
	for _, v := range buckets {
		if v > maxVal {
			maxVal = v
		}
	}
	pct := int(math.Round(maxVal))
	if pct > 100 {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	return pct
}

// aggregatePDHGPUEngines sums utilization across PIDs per GPU engine bucket and returns
// the maximum engine utilization (matching Windows 11 Task Manager's overall GPU metric).
func aggregatePDHGPUEngines(instances []pdhGPUInstance) int {
	if len(instances) == 0 {
		return 0
	}
	buckets := make(map[string]float64, 8)
	for _, it := range instances {
		addPDHGPUInstance(buckets, it.Name, it.Value)
	}
	return finalizePDHGPUBuckets(buckets)
}

func (s *Sampler) sampleGPU() (pct, tempC int, vramUsed, vramTotal uint64, gpuName string) {
	tempC = -1
	if s.nvmlEverReady {
		if p, tc, vu, vt, gn, ok := s.sampleNVMLLocked(); ok {
			s.nvmlFailStreak = 0
			return p, tc, vu, vt, gn
		}
		// Auto-recover after GPU driver reset / TDR without spamming LoadDLL on non-NVIDIA hosts.
		s.nvmlFailStreak++
		if s.nvmlFailStreak >= nvmlReinitThreshold && (s.nvmlLastReinit.IsZero() || time.Since(s.nvmlLastReinit) >= nvmlReinitCooldown) {
			s.nvmlLastReinit = time.Now()
			s.closeNVMLLocked()
			if s.initNVML() {
				s.GPUSource = "nvml"
				if p, tc, vu, vt, gn, ok := s.sampleNVMLLocked(); ok {
					s.nvmlFailStreak = 0
					return p, tc, vu, vt, gn
				}
			}
		}
	}

	if s.pdhReady {
		r1, _, _ := s.pdhCollect.Call(s.pdhQuery)
		if r1 != 0 {
			return -1, -1, 0, 0, ""
		}
		if !s.pdhPrimed {
			s.pdhPrimed = true
			return -1, -1, 0, 0, ""
		}
		var bufSize, itemCount uint32
		r1, _, _ = s.pdhGetArray.Call(
			s.pdhCounter,
			pdhFmtDouble,
			uintptr(unsafe.Pointer(&bufSize)),
			uintptr(unsafe.Pointer(&itemCount)),
			0,
		)
		if r1 != pdhMoreData || bufSize == 0 {
			return -1, -1, 0, 0, ""
		}
		if uint32(cap(s.pdhBuf)) < bufSize {
			s.pdhBuf = make([]byte, bufSize)
		} else {
			s.pdhBuf = s.pdhBuf[:bufSize]
		}
		r1, _, _ = s.pdhGetArray.Call(
			s.pdhCounter,
			pdhFmtDouble,
			uintptr(unsafe.Pointer(&bufSize)),
			uintptr(unsafe.Pointer(&itemCount)),
			uintptr(unsafe.Pointer(&s.pdhBuf[0])),
		)
		if r1 != 0 || itemCount == 0 {
			return -1, -1, 0, 0, ""
		}
		items := unsafe.Slice((*pdhFmtCounterValueItemW)(unsafe.Pointer(&s.pdhBuf[0])), int(itemCount))
		buckets := make(map[string]float64, 8)
		for _, it := range items {
			if it.FmtValue.CStatus != pdhCstatusValid && it.FmtValue.CStatus != pdhCstatusNewData {
				continue
			}
			name := ""
			if it.SzName != nil {
				name = ptrToStringUTF16(it.SzName)
			}
			addPDHGPUInstance(buckets, name, it.FmtValue.Value)
		}
		return finalizePDHGPUBuckets(buckets), -1, 0, 0, ""
	}

	return -1, -1, 0, 0, ""
}

func (s *Sampler) sampleNetwork() (upBps, downBps uint64) {
	var tablePtr *mibIfTable2
	r1, _, _ := procGetIfTable2.Call(uintptr(unsafe.Pointer(&tablePtr)))
	if r1 != 0 || tablePtr == nil {
		return 0, 0
	}
	defer procFreeMibTable.Call(uintptr(unsafe.Pointer(tablePtr)))

	rows := unsafe.Slice(&tablePtr.Table[0], int(tablePtr.NumEntries))
	nics := make(map[uint64][2]uint64, 4)
	active := 0
	for i := range rows {
		r := &rows[i]
		if r.OperStatus != ifOperStatusUp {
			continue
		}
		if r.Type == ifTypeSoftwareLo {
			continue
		}
		if (r.InterfaceAndOperStatusFlags & ifFlagHardware) == 0 {
			continue
		}
		if (r.InterfaceAndOperStatusFlags & ifFlagFilter) != 0 {
			continue
		}
		active++
		cur := nics[r.InterfaceLuid]
		cur[0] += r.InOctets
		cur[1] += r.OutOctets
		nics[r.InterfaceLuid] = cur
	}
	s.ActiveNICs = active
	return s.computeNetworkRatesByNIC(nics, time.Now())
}

const maxSampleInterval = 15 * time.Second

// isSleepGapOrClockJump detects system suspend/resume (where Go's monotonic clock on
// Windows freezes while wall clock advances) and negative/excessive intervals.
func isSleepGapOrClockJump(prevAt, now time.Time) bool {
	monoDelta := now.Sub(prevAt)
	if monoDelta <= 0 || monoDelta > maxSampleInterval {
		return true
	}
	wallDelta := now.Round(0).Sub(prevAt.Round(0))
	if wallDelta < 0 || wallDelta > maxSampleInterval {
		return true
	}
	return false
}

func (s *Sampler) computeNetworkRates(totalIn, totalOut uint64, now time.Time) (upBps, downBps uint64) {
	return s.computeNetworkRatesByNIC(map[uint64][2]uint64{0: {totalIn, totalOut}}, now)
}

// computeNetworkRatesByNIC tracks cumulative octets per NIC InterfaceLuid so that
// plugging/reconnecting a NIC with large historical byte counters never causes a fake
// speed spike, and unplugging one NIC never drops another NIC's traffic delta.
func (s *Sampler) computeNetworkRatesByNIC(nics map[uint64][2]uint64, now time.Time) (upBps, downBps uint64) {
	if !s.hasPrevNet || s.prevNetAt.IsZero() || isSleepGapOrClockJump(s.prevNetAt, now) {
		s.hasPrevNet = true
		s.prevNetByLUID = make(map[uint64][2]uint64, len(nics))
		for luid, v := range nics {
			s.prevNetByLUID[luid] = v
		}
		s.prevNetAt = now
		return 0, 0
	}

	dt := now.Sub(s.prevNetAt).Seconds()
	var dIn, dOut uint64
	next := make(map[uint64][2]uint64, len(nics))
	for luid, cur := range nics {
		next[luid] = cur
		old, existed := s.prevNetByLUID[luid]
		if !existed {
			// Newly appeared NIC: prime its baseline for the next tick instead of counting historical bytes.
			continue
		}
		if cur[0] >= old[0] {
			dIn += cur[0] - old[0]
		}
		if cur[1] >= old[1] {
			dOut += cur[1] - old[1]
		}
	}
	s.prevNetByLUID = next
	s.prevNetAt = now

	if dt <= 0.05 {
		return 0, 0
	}
	upBps = uint64(math.Round(float64(dOut) / dt))
	downBps = uint64(math.Round(float64(dIn) / dt))
	return upBps, downBps
}

func FormatSpeed(bps uint64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bps < kb:
		return fmt.Sprintf("%dB/s", bps)
	case bps < mb:
		return fmt.Sprintf("%.0fKB/s", float64(bps)/float64(kb))
	case bps < gb:
		return fmt.Sprintf("%.1fMB/s", float64(bps)/float64(mb))
	default:
		return fmt.Sprintf("%.2fGB/s", float64(bps)/float64(gb))
	}
}

func FormatPercent(v int) string {
	if v < 0 {
		return "--"
	}
	return fmt.Sprintf("%d%%", v)
}

// PercentColorARGB returns the ARGB hex color for a usage percentage.
func PercentColorARGB(v int) uint32 {
	switch {
	case v < 0:
		return 0xFFCBD0D6
	case v < 70:
		return 0xFF6CE89E // mint green
	case v < 85:
		return 0xFFF7BC73 // warm orange
	default:
		return 0xFFFF6B6B // coral red
	}
}
