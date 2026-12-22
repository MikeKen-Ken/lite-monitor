package main

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type Metrics struct {
	CPU     int
	GPU     int // -1 when unavailable
	Mem     int
	UpBps   uint64
	DownBps uint64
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

	hasPrevNet bool
	prevIn     uint64
	prevOut    uint64
	prevNetAt  time.Time

	nvmlReady   bool
	nvmlDLL     *syscall.DLL
	nvmlInit    *syscall.Proc
	nvmlShut    *syscall.Proc
	nvmlGetCnt      *syscall.Proc
	nvmlGetHdl      *syscall.Proc
	nvmlGetUtil     *syscall.Proc
	nvmlGetProcUtil *syscall.Proc
	nvmlHandles     []uintptr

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

	ActiveNICs int
	GPUSource  string
}

func NewSampler() *Sampler {
	s := &Sampler{GPUSource: "none"}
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

	s.nvmlReady = true
	s.nvmlDLL = dll
	s.nvmlInit = initProc
	s.nvmlShut = shutProc
	s.nvmlGetCnt = cntProc
	s.nvmlGetHdl = hdlProc
	s.nvmlGetUtil = utilProc
	if procUtil, err := dll.FindProc("nvmlDeviceGetProcessUtilization"); err == nil {
		s.nvmlGetProcUtil = procUtil
	}
	s.nvmlHandles = handles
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

	s.pdhReady = true
	s.pdhDLL = dll
	s.pdhOpenQuery = openP
	s.pdhAddCounter = addP
	s.pdhCollect = colP
	s.pdhGetArray = arrP
	s.pdhCloseQuery = clsP
	s.pdhQuery = query
	s.pdhCounter = counter
	return true
}

func (s *Sampler) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.nvmlReady {
		if s.nvmlShut != nil {
			_, _, _ = s.nvmlShut.Call()
		}
		if s.nvmlDLL != nil {
			_ = s.nvmlDLL.Release()
		}
		s.nvmlReady = false
		s.nvmlHandles = nil
	}
	if s.pdhReady {
		if s.pdhCloseQuery != nil && s.pdhQuery != 0 {
			_, _, _ = s.pdhCloseQuery.Call(s.pdhQuery)
		}
		if s.pdhDLL != nil {
			_ = s.pdhDLL.Release()
		}
		s.pdhReady = false
		s.pdhQuery = 0
		s.pdhCounter = 0
		s.pdhBuf = nil
	}
}

func (s *Sampler) Sample() Metrics {
	s.mu.Lock()
	defer s.mu.Unlock()

	cpu := s.sampleCPU()
	mem := sampleMemory()
	gpu := s.sampleGPU()
	up, down := s.sampleNetwork()
	return Metrics{
		CPU:     cpu,
		GPU:     gpu,
		Mem:     mem,
		UpBps:   up,
		DownBps: down,
	}
}

func (s *Sampler) sampleCPU() int {
	var idle, kernel, user fileTime
	r1, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r1 == 0 {
		return 0
	}
	i := idle.uint64()
	k := kernel.uint64()
	u := user.uint64()

	if !s.hasPrevCPU {
		s.hasPrevCPU = true
		s.prevIdle, s.prevKernel, s.prevUser = i, k, u
		return 0
	}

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
	if total == 0 {
		return 0
	}
	var busy uint64
	if total > dIdle {
		busy = total - dIdle
	}
	pct := int(math.Round(float64(busy) * 100.0 / float64(total)))
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func sampleMemory() int {
	var ms memoryStatusEx
	ms.DwLength = uint32(unsafe.Sizeof(ms))
	r1, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r1 == 0 {
		return 0
	}
	if ms.DwMemoryLoad > 100 {
		return 100
	}
	return int(ms.DwMemoryLoad)
}

func (s *Sampler) sampleGPU() int {
	if s.nvmlReady {
		maxGPU := -1
		for _, h := range s.nvmlHandles {
			var util nvmlUtilization
			r1, _, _ := s.nvmlGetUtil.Call(h, uintptr(unsafe.Pointer(&util)))
			if r1 == 0 {
				v := int(util.GPU)
				if v > 100 {
					v = 100
				}
				if v > maxGPU {
					maxGPU = v
				}
			}
		}
		if maxGPU >= 0 {
			return maxGPU
		}
	}

	if s.pdhReady {
		r1, _, _ := s.pdhCollect.Call(s.pdhQuery)
		if r1 != 0 {
			return -1
		}
		if !s.pdhPrimed {
			s.pdhPrimed = true
			return -1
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
			return -1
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
			return -1
		}
		items := unsafe.Slice((*pdhFmtCounterValueItemW)(unsafe.Pointer(&s.pdhBuf[0])), int(itemCount))
		var sum float64
		for _, it := range items {
			if it.FmtValue.CStatus == pdhCstatusValid || it.FmtValue.CStatus == pdhCstatusNewData {
				if it.FmtValue.Value > 0 {
					sum += it.FmtValue.Value
				}
			}
		}
		pct := int(math.Round(sum))
		if pct > 100 {
			pct = 100
		}
		if pct < 0 {
			pct = 0
		}
		return pct
	}

	return -1
}

func (s *Sampler) sampleNetwork() (upBps, downBps uint64) {
	var tablePtr *mibIfTable2
	r1, _, _ := procGetIfTable2.Call(uintptr(unsafe.Pointer(&tablePtr)))
	if r1 != 0 || tablePtr == nil {
		return 0, 0
	}
	defer procFreeMibTable.Call(uintptr(unsafe.Pointer(tablePtr)))

	rows := unsafe.Slice(&tablePtr.Table[0], int(tablePtr.NumEntries))
	var totalIn, totalOut uint64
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
		totalIn += r.InOctets
		totalOut += r.OutOctets
	}
	s.ActiveNICs = active

	now := time.Now()
	if !s.hasPrevNet {
		s.hasPrevNet = true
		s.prevIn = totalIn
		s.prevOut = totalOut
		s.prevNetAt = now
		return 0, 0
	}

	dt := now.Sub(s.prevNetAt).Seconds()
	var dIn, dOut uint64
	if totalIn >= s.prevIn {
		dIn = totalIn - s.prevIn
	}
	if totalOut >= s.prevOut {
		dOut = totalOut - s.prevOut
	}
	s.prevIn = totalIn
	s.prevOut = totalOut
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
