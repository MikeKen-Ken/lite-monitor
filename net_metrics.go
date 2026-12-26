package main

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

type NetProcEntry struct {
	Name      string
	Count     int
	TCPConns  int
	UDPConns  int
	UpBps     uint64
	DownBps   uint64
	HasSpeed  bool
	SamplePID uint32
}

const (
	processQueryLimitedInformation = 0x1000
	tokenElevationClass            = 20
	errorInsufficientBuffer        = 122
	errorAlreadyExists             = 183

	afInet  = 2
	afInet6 = 23

	tcpTableOwnerPidAll = 5
	udpTableOwnerPid    = 1

	mibTcpStateSynSent   = 3
	mibTcpStateSynRcvd   = 4
	mibTcpStateEstab     = 5
	mibTcpStateCloseWait = 8

	// ETW constants
	kernelLoggerName           = "NT Kernel Logger"
	wnodeFlagTracedGuid        = 0x00020000
	eventTraceRealTimeMode     = 0x00000100
	eventTraceFlagNetworkTcpIp = 0x00010000
	eventTraceControlStop      = 1
	processTraceModeRealTime   = 0x00000100
	processTraceModeEventRec   = 0x10000000
	invalidProcessTraceHandle  = ^uintptr(0)
)

var (
	procQueryFullProcessImageNameW = modKernel32.NewProc("QueryFullProcessImageNameW")
	procGetExtendedTcpTable        = modIphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable        = modIphlpapi.NewProc("GetExtendedUdpTable")

	procStartTraceW   = modAdvapi32.NewProc("StartTraceW")
	procControlTraceW = modAdvapi32.NewProc("ControlTraceW")
	procOpenTraceW    = modAdvapi32.NewProc("OpenTraceW")
	procProcessTrace  = modAdvapi32.NewProc("ProcessTrace")
	procCloseTrace    = modAdvapi32.NewProc("CloseTrace")

	// SystemTraceControlGuid = {9e814aad-3204-11d2-9a82-006008a86939}
	systemTraceControlGuid = [16]byte{
		0xad, 0x4a, 0x81, 0x9e, 0x04, 0x32, 0xd2, 0x11,
		0x9a, 0x82, 0x00, 0x60, 0x08, 0xa8, 0x69, 0x39,
	}
	// TcpIpGuid = {9a280ac0-c8e0-11d1-84e2-00c04fb998a2}
	etwTcpIpGuid = [16]byte{
		0xc0, 0x0a, 0x28, 0x9a, 0xe0, 0xc8, 0xd1, 0x11,
		0x84, 0xe2, 0x00, 0xc0, 0x4f, 0xb9, 0x98, 0xa2,
	}
	// UdpIpGuid = {bf3a50c5-a9c9-4988-a005-2df0b7c80f80}
	etwUdpIpGuid = [16]byte{
		0xc5, 0x50, 0x3a, 0xbf, 0xc9, 0xa9, 0x88, 0x49,
		0xa0, 0x05, 0x2d, 0xf0, 0xb7, 0xc8, 0x0f, 0x80,
	}
)

// GetProcessImagePath returns the full executable path for pid, or "" on failure.
func GetProcessImagePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)

	bufSize := uint32(1024)
	for bufSize <= 32768 {
		buf := make([]uint16, bufSize)
		size := bufSize
		r1, _, callErr := procQueryFullProcessImageNameW.Call(
			uintptr(h),
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
		)
		if r1 != 0 && size > 0 {
			return string(utf16.Decode(buf[:size]))
		}
		if callErr == syscall.Errno(errorInsufficientBuffer) {
			bufSize *= 2
			continue
		}
		return ""
	}
	return ""
}

// IsProcessElevated reports whether the current process runs with administrator privileges.
func IsProcessElevated() bool {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}
	var tok syscall.Token
	if err := syscall.OpenProcessToken(h, syscall.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()

	var elev uint32
	var retLen uint32
	err = syscall.GetTokenInformation(
		tok,
		tokenElevationClass,
		(*byte)(unsafe.Pointer(&elev)),
		uint32(unsafe.Sizeof(elev)),
		&retLen,
	)
	if err != nil {
		return false
	}
	return elev != 0
}

func isActiveTCPState(state uint32) bool {
	switch state {
	case mibTcpStateSynSent, mibTcpStateSynRcvd, mibTcpStateEstab, mibTcpStateCloseWait:
		return true
	default:
		return false
	}
}

func queryExtendedTable(proc *syscall.LazyProc, af uint32, tableClass uint32) []byte {
	var size uint32
	r1, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(tableClass), 0)
	if r1 != errorInsufficientBuffer && r1 != 0 {
		return nil
	}
	for attempt := 0; attempt < 3; attempt++ {
		if size == 0 {
			return nil
		}
		alloc := size + 2048
		buf := make([]byte, alloc)
		cur := alloc
		r1, _, _ = proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&cur)),
			0,
			uintptr(af),
			uintptr(tableClass),
			0,
		)
		if r1 == 0 {
			if int(cur) <= len(buf) {
				return buf[:cur]
			}
			return buf
		}
		if r1 == errorInsufficientBuffer {
			size = cur
			continue
		}
		return nil
	}
	return nil
}

func sampleConnectionsByPID() (tcpByPID map[uint32]int, udpByPID map[uint32]int) {
	tcpByPID = make(map[uint32]int, 64)
	udpByPID = make(map[uint32]int, 64)

	// TCP IPv4: MIB_TCPROW_OWNER_PID = 24 bytes (state@0, ..., pid@20)
	if buf := queryExtendedTable(procGetExtendedTcpTable, afInet, tcpTableOwnerPidAll); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[0:]))
		const rowSize = 24
		for i := 0; i < n; i++ {
			off := 4 + i*rowSize
			if off+rowSize > len(buf) {
				break
			}
			state := binary.LittleEndian.Uint32(buf[off:])
			if !isActiveTCPState(state) {
				continue
			}
			pid := binary.LittleEndian.Uint32(buf[off+20:])
			if pid != 0 {
				tcpByPID[pid]++
			}
		}
	}

	// TCP IPv6: MIB_TCP6ROW_OWNER_PID = 56 bytes (state@48, pid@52)
	if buf := queryExtendedTable(procGetExtendedTcpTable, afInet6, tcpTableOwnerPidAll); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[0:]))
		const rowSize = 56
		for i := 0; i < n; i++ {
			off := 4 + i*rowSize
			if off+rowSize > len(buf) {
				break
			}
			state := binary.LittleEndian.Uint32(buf[off+48:])
			if !isActiveTCPState(state) {
				continue
			}
			pid := binary.LittleEndian.Uint32(buf[off+52:])
			if pid != 0 {
				tcpByPID[pid]++
			}
		}
	}

	// UDP IPv4: MIB_UDPROW_OWNER_PID = 12 bytes (pid@8)
	if buf := queryExtendedTable(procGetExtendedUdpTable, afInet, udpTableOwnerPid); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[0:]))
		const rowSize = 12
		for i := 0; i < n; i++ {
			off := 4 + i*rowSize
			if off+rowSize > len(buf) {
				break
			}
			pid := binary.LittleEndian.Uint32(buf[off+8:])
			if pid != 0 {
				udpByPID[pid]++
			}
		}
	}

	// UDP IPv6: MIB_UDP6ROW_OWNER_PID = 28 bytes (pid@24)
	if buf := queryExtendedTable(procGetExtendedUdpTable, afInet6, udpTableOwnerPid); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[0:]))
		const rowSize = 28
		for i := 0; i < n; i++ {
			off := 4 + i*rowSize
			if off+rowSize > len(buf) {
				break
			}
			pid := binary.LittleEndian.Uint32(buf[off+24:])
			if pid != 0 {
				udpByPID[pid]++
			}
		}
	}

	return tcpByPID, udpByPID
}

// AggregateNetProcesses merges network entries sharing the same normalized process name
// (case-insensitive), filters out inactive rows, sorts descending by speed (when hasSpeed)
// or weighted connection count (TCP*2 + UDP), and caps at limit.
func AggregateNetProcesses(items []NetProcEntry, hasSpeed bool, limit int) []NetProcEntry {
	if limit <= 0 {
		limit = 8
	}
	groups := make(map[string]*NetProcEntry, len(items))
	for _, it := range items {
		norm := NormalizeProcName(it.Name)
		key := strings.ToLower(norm)
		cnt := it.Count
		if cnt <= 0 {
			cnt = 1
		}
		b, ok := groups[key]
		if !ok {
			groups[key] = &NetProcEntry{
				Name:      norm,
				Count:     cnt,
				TCPConns:  it.TCPConns,
				UDPConns:  it.UDPConns,
				UpBps:     it.UpBps,
				DownBps:   it.DownBps,
				HasSpeed:  hasSpeed,
				SamplePID: it.SamplePID,
			}
			continue
		}
		b.Count += cnt
		b.TCPConns += it.TCPConns
		b.UDPConns += it.UDPConns
		b.UpBps += it.UpBps
		b.DownBps += it.DownBps
		if b.SamplePID == 0 && it.SamplePID != 0 {
			b.SamplePID = it.SamplePID
		}
	}

	out := make([]NetProcEntry, 0, len(groups))
	for _, e := range groups {
		conns := e.TCPConns + e.UDPConns
		speed := e.UpBps + e.DownBps
		if hasSpeed {
			if speed == 0 && conns == 0 {
				continue
			}
		} else {
			if conns == 0 {
				continue
			}
		}
		out = append(out, *e)
	}

	sort.Slice(out, func(i, j int) bool {
		if hasSpeed {
			si := out[i].UpBps + out[i].DownBps
			sj := out[j].UpBps + out[j].DownBps
			if si != sj {
				return si > sj
			}
		}
		wi := out[i].TCPConns*2 + out[i].UDPConns
		wj := out[j].TCPConns*2 + out[j].UDPConns
		if wi != wj {
			return wi > wj
		}
		if out[i].TCPConns != out[j].TCPConns {
			return out[i].TCPConns > out[j].TCPConns
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SampleNetworkTop samples active network processes. When etw is non-nil and actively
// collecting per-PID ETW rates, hasSpeed is true and entries include UpBps/DownBps.
// Otherwise it falls back cleanly to zero-admin TCP/UDP connection counts.
func SampleNetworkTop(limit int, etw *NetSpeedTracker) (entries []NetProcEntry, hasSpeed bool) {
	raw, _ := queryRawProcesses()
	tcpByPID, udpByPID := sampleConnectionsByPID()

	var rates map[uint32][2]uint64
	if etw != nil && etw.Active() {
		rates, hasSpeed = etw.snapshotRates()
	}

	pidSet := make(map[uint32]struct{}, len(tcpByPID)+len(udpByPID)+len(rates))
	for pid := range tcpByPID {
		pidSet[pid] = struct{}{}
	}
	for pid := range udpByPID {
		pidSet[pid] = struct{}{}
	}
	if hasSpeed {
		for pid := range rates {
			pidSet[pid] = struct{}{}
		}
	}

	pids := make([]uint32, 0, len(pidSet))
	for pid := range pidSet {
		if pid != 0 {
			pids = append(pids, pid)
		}
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })

	items := make([]NetProcEntry, 0, len(pids))
	for _, pid := range pids {
		name := "System"
		if p, ok := raw[pid]; ok && p.Name != "" {
			name = p.Name
		} else if pid != 4 {
			if hasSpeed {
				if r, ok := rates[pid]; ok && (r[0] > 0 || r[1] > 0) {
					name = "PID " + strconv.FormatUint(uint64(pid), 10)
				} else {
					continue
				}
			} else {
				continue
			}
		}
		var up, down uint64
		if hasSpeed {
			r := rates[pid]
			up, down = r[0], r[1]
		}
		items = append(items, NetProcEntry{
			Name:      name,
			Count:     1,
			TCPConns:  tcpByPID[pid],
			UDPConns:  udpByPID[pid],
			UpBps:     up,
			DownBps:   down,
			HasSpeed:  hasSpeed,
			SamplePID: pid,
		})
	}

	return AggregateNetProcesses(items, hasSpeed, limit), hasSpeed
}

// --- Optional On-Demand Elevated ETW Network Speed Tracker ---

// Exact amd64 layout of EVENT_TRACE_PROPERTIES (120 bytes).
type eventTraceProperties struct {
	WnodeBufferSize       uint32
	WnodeProviderId       uint32
	WnodeHistoricalCtx    uint64
	WnodeTimeStamp        int64
	WnodeGuid             [16]byte
	WnodeClientContext    uint32
	WnodeFlags            uint32
	BufferSize            uint32
	MinimumBuffers        uint32
	MaximumBuffers        uint32
	MaximumFileSize       uint32
	LogFileMode           uint32
	FlushTimer            uint32
	EnableFlags           uint32
	AgeLimit              int32
	NumberOfBuffers       uint32
	FreeBuffers           uint32
	EventsLost            uint32
	BuffersWritten        uint32
	LogBuffersLost        uint32
	RealTimeBuffersLost   uint32
	LoggerThreadId        uintptr
	LogFileNameOffset     uint32
	LoggerNameOffset      uint32
}

// Exact amd64 layout of EVENT_TRACE (88 bytes).
type etwEventTrace struct {
	HeaderSize         uint16
	HeaderType         uint8
	HeaderMarkerFlags  uint8
	HeaderEventType    uint8
	HeaderLevel        uint8
	HeaderVersion      uint16
	HeaderThreadId     uint32
	HeaderProcessId    uint32
	HeaderTimeStamp    int64
	HeaderGuid         [16]byte
	HeaderClientCtx    uint64
	InstanceId         uint32
	ParentInstanceId   uint32
	ParentGuid         [16]byte
	MofData            uintptr
	MofLength          uint32
	ClientContext      uint32
}

// Exact amd64 layout of TRACE_LOGFILE_HEADER (280 bytes).
type etwTraceLogfileHeader struct {
	BufferSize         uint32
	VersionUnion       uint32
	ProviderVersion    uint32
	NumberOfProcessors uint32
	EndTime            int64
	TimerResolution    uint32
	MaximumFileSize    uint32
	LogFileMode        uint32
	BuffersWritten     uint32
	LogInstanceGuid    [16]byte
	LoggerName         *uint16
	LogFileName        *uint16
	TimeZone           syscall.Timezoneinformation
	_                  uint32 // align int64 BootTime
	BootTime           int64
	PerfFreq           int64
	StartTime          int64
	ReservedFlags      uint32
	BuffersLost        uint32
}

// Exact amd64 layout of EVENT_TRACE_LOGFILEW (448 bytes).
type eventTraceLogfileW struct {
	LogFileName         *uint16
	LoggerName          *uint16
	CurrentTime         int64
	BuffersRead         uint32
	ProcessTraceMode    uint32
	CurrentEvent        etwEventTrace
	LogfileHeader       etwTraceLogfileHeader
	BufferCallback      uintptr
	BufferSize          uint32
	Filled              uint32
	EventsLost          uint32
	_                   uint32 // align uintptr EventRecordCallback
	EventRecordCallback uintptr
	IsKernelTrace       uint32
	_                   uint32 // align uintptr Context
	Context             uintptr
}

// Exact amd64 layout of EVENT_RECORD (112 bytes).
type etwEventRecord struct {
	Size              uint16
	HeaderType        uint16
	Flags             uint16
	EventProperty     uint16
	ThreadId          uint32
	ProcessId         uint32
	TimeStamp         int64
	ProviderId        [16]byte
	DescId            uint16
	DescVersion       uint8
	DescChannel       uint8
	DescLevel         uint8
	DescOpcode        uint8
	DescTask          uint16
	DescKeyword       uint64
	ProcessorTime     uint64
	ActivityId        [16]byte
	BufferContext     uint32
	ExtendedDataCount uint16
	UserDataLength    uint16
	ExtendedData      uintptr
	UserData          unsafe.Pointer
	UserContext       uintptr
}

var (
	etwCallbackOnce  sync.Once
	etwCallbackPtr   uintptr
	activeNetTracker atomic.Pointer[NetSpeedTracker]
)

func getETWEventCallback() uintptr {
	etwCallbackOnce.Do(func() {
		etwCallbackPtr = syscall.NewCallback(func(rec *etwEventRecord) uintptr {
			if rec == nil {
				return 0
			}
			tracker := activeNetTracker.Load()
			if tracker == nil {
				return 0
			}
			if curGen := tracker.activeGen.Load(); curGen == 0 || rec.UserContext != uintptr(curGen) {
				return 0
			}
			if rec.UserData == nil || rec.UserDataLength < 8 {
				return 0
			}
			if rec.ProviderId != etwTcpIpGuid && rec.ProviderId != etwUdpIpGuid {
				return 0
			}
			var isSend, isRecv bool
			switch rec.DescOpcode {
			case 10, 26: // SendIPV4, SendIPV6
				isSend = true
			case 11, 27: // RecvIPV4, RecvIPV6
				isRecv = true
			default:
				return 0
			}
			data := unsafe.Slice((*byte)(rec.UserData), int(rec.UserDataLength))
			pid := binary.LittleEndian.Uint32(data[0:4])
			size := uint64(binary.LittleEndian.Uint32(data[4:8]))
			if pid == 0 || size == 0 {
				return 0
			}
			tracker.addBytes(pid, size, isSend, isRecv)
			return 0
		})
	})
	return etwCallbackPtr
}

func makeKernelTraceProps() []byte {
	nameUTF16, _ := syscall.UTF16FromString(kernelLoggerName)
	const headerSize = unsafe.Sizeof(eventTraceProperties{})
	nameBytes := len(nameUTF16) * 2
	// Reserve extra space for optional log file name null terminator.
	total := int(headerSize) + nameBytes + 64
	buf := make([]byte, total)

	props := (*eventTraceProperties)(unsafe.Pointer(&buf[0]))
	props.WnodeBufferSize = uint32(total)
	props.WnodeGuid = systemTraceControlGuid
	props.WnodeClientContext = 1 // QPC
	props.WnodeFlags = wnodeFlagTracedGuid
	props.BufferSize = 64 // KB
	props.MinimumBuffers = 2
	props.MaximumBuffers = 16
	props.LogFileMode = eventTraceRealTimeMode
	props.FlushTimer = 1
	props.EnableFlags = eventTraceFlagNetworkTcpIp
	props.LoggerNameOffset = uint32(headerSize)

	dst := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[headerSize])), len(nameUTF16))
	copy(dst, nameUTF16)
	return buf
}

// NetSpeedTracker runs an optional on-demand elevated ETW NT Kernel Logger session
// to measure per-PID network bytes/sec. It must only be started when the network popup
// is open and stopped immediately when switching away or closing.
type NetSpeedTracker struct {
	mu            sync.Mutex
	active        atomic.Bool
	activeGen     atomic.Uint64
	nextGen       uint64
	sessionHandle uintptr
	traceHandle   uintptr
	doneCh        chan struct{}

	dataMu    sync.Mutex
	totals    map[uint32][2]uint64 // cumulative [send, recv] bytes per PID
	prev      map[uint32][2]uint64
	prevAt    time.Time
	lastRates map[uint32][2]uint64
}

func NewNetSpeedTracker() *NetSpeedTracker {
	return &NetSpeedTracker{
		totals: make(map[uint32][2]uint64, 64),
		prev:   make(map[uint32][2]uint64, 64),
	}
}

func (t *NetSpeedTracker) Active() bool {
	return t.active.Load()
}

func (t *NetSpeedTracker) addBytes(pid uint32, size uint64, isSend, isRecv bool) {
	t.dataMu.Lock()
	cur := t.totals[pid]
	if isSend {
		cur[0] += size
	} else if isRecv {
		cur[1] += size
	}
	t.totals[pid] = cur
	t.dataMu.Unlock()
}

func (t *NetSpeedTracker) snapshotRates() (map[uint32][2]uint64, bool) {
	return t.snapshotRatesAt(time.Now())
}

func (t *NetSpeedTracker) snapshotRatesAt(now time.Time) (map[uint32][2]uint64, bool) {
	t.dataMu.Lock()
	defer t.dataMu.Unlock()

	if t.prevAt.IsZero() || isSleepGapOrClockJump(t.prevAt, now) {
		t.prevAt = now
		for pid, v := range t.totals {
			t.prev[pid] = v
		}
		t.lastRates = nil
		return nil, false
	}

	dt := now.Sub(t.prevAt).Seconds()
	if dt < 0.05 {
		if t.lastRates != nil {
			out := make(map[uint32][2]uint64, len(t.lastRates))
			for pid, v := range t.lastRates {
				out[pid] = v
			}
			return out, true
		}
		return nil, false
	}

	rates := make(map[uint32][2]uint64, len(t.totals))
	for pid, cur := range t.totals {
		old := t.prev[pid]
		var ds, dr uint64
		if cur[0] >= old[0] {
			ds = cur[0] - old[0]
		}
		if cur[1] >= old[1] {
			dr = cur[1] - old[1]
		}
		t.prev[pid] = cur
		if ds > 0 || dr > 0 {
			rates[pid] = [2]uint64{
				uint64(math.Round(float64(ds) / dt)),
				uint64(math.Round(float64(dr) / dt)),
			}
		}
	}
	t.prevAt = now
	t.lastRates = rates

	out := make(map[uint32][2]uint64, len(rates))
	for pid, v := range rates {
		out[pid] = v
	}
	return out, true
}

// Start attempts to begin the elevated NT Kernel Logger network trace.
// Returns false safely without touching any existing trace if not elevated or unavailable.
func (t *NetSpeedTracker) Start() bool {
	if !IsProcessElevated() {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active.Load() {
		return true
	}

	namePtr, err := syscall.UTF16PtrFromString(kernelLoggerName)
	if err != nil {
		return false
	}
	props := makeKernelTraceProps()
	var sessionHandle uintptr
	r1, _, _ := procStartTraceW.Call(
		uintptr(unsafe.Pointer(&sessionHandle)),
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(&props[0])),
	)
	if r1 == errorAlreadyExists || r1 != 0 {
		return false
	}

	t.nextGen++
	gen := t.nextGen

	var logFile eventTraceLogfileW
	logFile.LoggerName = namePtr
	logFile.ProcessTraceMode = processTraceModeRealTime | processTraceModeEventRec
	logFile.EventRecordCallback = getETWEventCallback()
	logFile.Context = uintptr(gen)

	traceHandle, _, _ := procOpenTraceW.Call(uintptr(unsafe.Pointer(&logFile)))
	if traceHandle == 0 || traceHandle == invalidProcessTraceHandle {
		stopProps := makeKernelTraceProps()
		_, _, _ = procControlTraceW.Call(
			sessionHandle,
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&stopProps[0])),
			eventTraceControlStop,
		)
		return false
	}

	t.dataMu.Lock()
	t.totals = make(map[uint32][2]uint64, 64)
	t.prev = make(map[uint32][2]uint64, 64)
	t.prevAt = time.Time{}
	t.lastRates = nil
	t.dataMu.Unlock()

	t.sessionHandle = sessionHandle
	t.traceHandle = traceHandle
	done := make(chan struct{})
	t.doneCh = done
	t.activeGen.Store(gen)
	activeNetTracker.Store(t)
	t.active.Store(true)

	go func(h uintptr, ch chan struct{}) {
		defer close(ch)
		handles := [1]uintptr{h}
		_, _, _ = procProcessTrace.Call(uintptr(unsafe.Pointer(&handles[0])), 1, 0, 0)
	}(traceHandle, done)

	return true
}

const etwStopTimeout = 2 * time.Second

func waitChanWithTimeout(done <-chan struct{}, timeout time.Duration) bool {
	if done == nil {
		return true
	}
	if timeout <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// Stop shuts down the ETW session and waits up to etwStopTimeout for the ProcessTrace
// goroutine to exit so UI interactions never hang indefinitely if ETW stalls.
func (t *NetSpeedTracker) Stop() {
	t.mu.Lock()
	if !t.active.Load() {
		t.mu.Unlock()
		return
	}
	sessionHandle := t.sessionHandle
	traceHandle := t.traceHandle
	done := t.doneCh
	t.sessionHandle = 0
	t.traceHandle = 0
	t.doneCh = nil
	t.activeGen.Store(0)
	t.active.Store(false)
	activeNetTracker.CompareAndSwap(t, nil)

	if namePtr, err := syscall.UTF16PtrFromString(kernelLoggerName); err == nil {
		stopProps := makeKernelTraceProps()
		_, _, _ = procControlTraceW.Call(
			sessionHandle,
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&stopProps[0])),
			eventTraceControlStop,
		)
	}
	if traceHandle != 0 && traceHandle != invalidProcessTraceHandle {
		_, _, _ = procCloseTrace.Call(traceHandle)
	}
	t.mu.Unlock()

	_ = waitChanWithTimeout(done, etwStopTimeout)
}
