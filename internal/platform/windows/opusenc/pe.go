//go:build windows

package opusenc

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	peMachineAMD64   = 0x8664
	peMagicPE32Plus  = 0x20b
	peMaxImageSize   = 1 << 30
	peMaxSections    = 96
	peDataDirCount   = 16
	peSectionHdrSize = 40

	imageScnMemExecute = 0x20000000
	imageScnMemRead    = 0x40000000
	imageScnMemWrite   = 0x80000000

	memCommit  = 0x00001000
	memReserve = 0x00002000
	memRelease = 0x00008000

	pageNoAccess         = 0x01
	pageReadOnly         = 0x02
	pageReadWrite        = 0x04
	pageExecute          = 0x10
	pageExecuteRead      = 0x20
	pageExecuteReadWrite = 0x40

	dllProcessAttach = 1

	imageRelBasedAbsolute = 0
	imageRelBasedHighLow  = 3
	imageRelBasedDir64    = 10
)

const currentProcessHandle = ^uintptr(0)

type opusAPI struct {
	encoderCreate  uintptr
	encode         uintptr
	encoderDestroy uintptr
}

type peSection struct {
	name            string
	virtualSize     uint32
	virtualAddress  uint32
	rawSize         uint32
	rawPointer      uint32
	characteristics uint32
}

type peDataDir struct {
	rva  uint32
	size uint32
}

type peHeaders struct {
	data          []byte
	imageBase     uint64
	sizeOfImage   uint32
	sizeOfHeaders uint32
	entryPoint    uint32
	sectionAlign  uint32
	sections      []peSection
	dirs          [peDataDirCount]peDataDir
}

type winProcs struct {
	virtualAlloc       uintptr
	virtualProtect     uintptr
	virtualFree        uintptr
	loadLibraryW       uintptr
	getProcAddress     uintptr
	writeProcessMemory uintptr
	readProcessMemory  uintptr
}

func loadWinProcs() (*winProcs, error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	find := func(name string) (uintptr, error) {
		proc := kernel32.NewProc(name)
		if err := proc.Find(); err != nil {
			return 0, fmt.Errorf("resolve kernel32!%s: %w", name, err)
		}
		return proc.Addr(), nil
	}
	var wp winProcs
	var err error
	if wp.virtualAlloc, err = find("VirtualAlloc"); err != nil {
		return nil, err
	}
	if wp.virtualProtect, err = find("VirtualProtect"); err != nil {
		return nil, err
	}
	if wp.virtualFree, err = find("VirtualFree"); err != nil {
		return nil, err
	}
	if wp.loadLibraryW, err = find("LoadLibraryW"); err != nil {
		return nil, err
	}
	if wp.getProcAddress, err = find("GetProcAddress"); err != nil {
		return nil, err
	}
	if wp.writeProcessMemory, err = find("WriteProcessMemory"); err != nil {
		return nil, err
	}
	if wp.readProcessMemory, err = find("ReadProcessMemory"); err != nil {
		return nil, err
	}
	return &wp, nil
}

func win32Error(op string, errno syscall.Errno) error {
	if errno == 0 {
		return fmt.Errorf("%s failed: unknown Win32 error", op)
	}
	return fmt.Errorf("%s failed: %w", op, errno)
}

func readAt(data []byte, off, size uint64) ([]byte, error) {
	if off > uint64(len(data)) || size > uint64(len(data))-off {
		return nil, fmt.Errorf("out of bounds: offset=0x%x size=0x%x fileSize=0x%x", off, size, len(data))
	}
	return data[int(off):int(off+size)], nil
}

func alignUp(v, align uint64) uint64 {
	return (v + align - 1) &^ (align - 1)
}

func parsePE(data []byte) (*peHeaders, error) {
	dos, err := readAt(data, 0, 0x40)
	if err != nil {
		return nil, fmt.Errorf("DOS header: %w", err)
	}
	if binary.LittleEndian.Uint16(dos[0:2]) != 0x5a4d {
		return nil, fmt.Errorf("not a PE image: missing MZ signature")
	}
	peOff := uint64(binary.LittleEndian.Uint32(dos[0x3c:0x40]))
	coff, err := readAt(data, peOff, 24)
	if err != nil {
		return nil, fmt.Errorf("PE header: %w", err)
	}
	if binary.LittleEndian.Uint32(coff[0:4]) != 0x00004550 {
		return nil, fmt.Errorf("not a PE image: missing PE signature")
	}
	machine := binary.LittleEndian.Uint16(coff[4:6])
	numSections := uint64(binary.LittleEndian.Uint16(coff[6:8]))
	sizeOfOptional := uint64(binary.LittleEndian.Uint16(coff[20:22]))
	if machine != peMachineAMD64 {
		return nil, fmt.Errorf("unsupported PE machine 0x%x (want AMD64 0x%x)", machine, peMachineAMD64)
	}
	if numSections == 0 || numSections > peMaxSections {
		return nil, fmt.Errorf("invalid section count %d", numSections)
	}
	if sizeOfOptional < 0x70 {
		return nil, fmt.Errorf("optional header too small: %d bytes", sizeOfOptional)
	}
	optOff := peOff + 24
	opt, err := readAt(data, optOff, sizeOfOptional)
	if err != nil {
		return nil, fmt.Errorf("optional header: %w", err)
	}
	if magic := binary.LittleEndian.Uint16(opt[0:2]); magic != peMagicPE32Plus {
		return nil, fmt.Errorf("unsupported optional header magic 0x%x (want PE32+ 0x%x)", magic, peMagicPE32Plus)
	}

	h := &peHeaders{
		data:          data,
		entryPoint:    binary.LittleEndian.Uint32(opt[0x10:0x14]),
		imageBase:     binary.LittleEndian.Uint64(opt[0x18:0x20]),
		sectionAlign:  binary.LittleEndian.Uint32(opt[0x20:0x24]),
		sizeOfImage:   binary.LittleEndian.Uint32(opt[0x38:0x3c]),
		sizeOfHeaders: binary.LittleEndian.Uint32(opt[0x3c:0x40]),
	}
	fileAlign := binary.LittleEndian.Uint32(opt[0x24:0x28])
	numDirs := binary.LittleEndian.Uint32(opt[0x6c:0x70])

	if h.imageBase == 0 || h.imageBase&0xffff != 0 {
		return nil, fmt.Errorf("invalid image base 0x%x", h.imageBase)
	}
	if h.sizeOfImage == 0 || uint64(h.sizeOfImage) > peMaxImageSize {
		return nil, fmt.Errorf("invalid image size 0x%x", h.sizeOfImage)
	}
	if h.sectionAlign == 0 || h.sectionAlign&(h.sectionAlign-1) != 0 || h.sectionAlign < 0x1000 {
		return nil, fmt.Errorf("invalid section alignment 0x%x", h.sectionAlign)
	}
	if fileAlign == 0 || fileAlign&(fileAlign-1) != 0 {
		return nil, fmt.Errorf("invalid file alignment 0x%x", fileAlign)
	}
	if h.sizeOfHeaders == 0 || uint64(h.sizeOfHeaders) > uint64(len(data)) || h.sizeOfHeaders > h.sizeOfImage {
		return nil, fmt.Errorf("invalid size of headers 0x%x", h.sizeOfHeaders)
	}
	if h.entryPoint != 0 && uint64(h.entryPoint) >= uint64(h.sizeOfImage) {
		return nil, fmt.Errorf("entry point RVA 0x%x outside image", h.entryPoint)
	}

	maxDirs := (sizeOfOptional - 0x70) / 8
	if uint64(numDirs) > maxDirs {
		return nil, fmt.Errorf("data directory count %d exceeds optional header space (%d)", numDirs, maxDirs)
	}
	if numDirs > peDataDirCount {
		return nil, fmt.Errorf("unsupported data directory count %d", numDirs)
	}
	for i := uint32(0); i < numDirs; i++ {
		off := 0x70 + uint64(i)*8
		h.dirs[i] = peDataDir{
			rva:  binary.LittleEndian.Uint32(opt[off : off+4]),
			size: binary.LittleEndian.Uint32(opt[off+4 : off+8]),
		}
	}

	secOff := optOff + sizeOfOptional
	secTable, err := readAt(data, secOff, numSections*peSectionHdrSize)
	if err != nil {
		return nil, fmt.Errorf("section table: %w", err)
	}
	h.sections = make([]peSection, 0, numSections)
	for i := uint64(0); i < numSections; i++ {
		raw := secTable[i*peSectionHdrSize : (i+1)*peSectionHdrSize]
		sec := peSection{
			name:            strings.TrimRight(string(raw[0:8]), "\x00"),
			virtualSize:     binary.LittleEndian.Uint32(raw[8:12]),
			virtualAddress:  binary.LittleEndian.Uint32(raw[12:16]),
			rawSize:         binary.LittleEndian.Uint32(raw[16:20]),
			rawPointer:      binary.LittleEndian.Uint32(raw[20:24]),
			characteristics: binary.LittleEndian.Uint32(raw[36:40]),
		}
		if uint64(sec.virtualAddress) >= uint64(h.sizeOfImage) {
			return nil, fmt.Errorf("section %q virtual address 0x%x outside image", sec.name, sec.virtualAddress)
		}
		if uint64(sec.virtualAddress)%uint64(h.sectionAlign) != 0 {
			return nil, fmt.Errorf("section %q virtual address 0x%x not aligned", sec.name, sec.virtualAddress)
		}
		size := uint64(sec.virtualSize)
		if uint64(sec.rawSize) > size {
			size = uint64(sec.rawSize)
		}
		alignedSize := alignUp(size, uint64(h.sectionAlign))
		if uint64(sec.virtualAddress)+alignedSize > uint64(h.sizeOfImage) {
			return nil, fmt.Errorf("section %q extends past image size", sec.name)
		}
		if sec.rawSize != 0 && uint64(sec.rawPointer)+uint64(sec.rawSize) > uint64(len(data)) {
			return nil, fmt.Errorf("section %q raw data out of file bounds", sec.name)
		}
		h.sections = append(h.sections, sec)
	}
	return h, nil
}

func (h *peHeaders) rvaToOffset(rva, size uint32) (uint64, error) {
	if uint64(rva)+uint64(size) > uint64(h.sizeOfImage) {
		return 0, fmt.Errorf("RVA 0x%x+0x%x outside image size 0x%x", rva, size, h.sizeOfImage)
	}
	if rva < h.sizeOfHeaders {
		if uint64(rva)+uint64(size) <= uint64(h.sizeOfHeaders) && uint64(rva)+uint64(size) <= uint64(len(h.data)) {
			return uint64(rva), nil
		}
		return 0, fmt.Errorf("RVA 0x%x (size 0x%x) not backed by headers", rva, size)
	}
	for _, sec := range h.sections {
		if uint64(rva) >= uint64(sec.virtualAddress) &&
			uint64(rva)+uint64(size) <= uint64(sec.virtualAddress)+uint64(sec.rawSize) {
			off := uint64(sec.rawPointer) + uint64(rva-sec.virtualAddress)
			if off+uint64(size) > uint64(len(h.data)) {
				return 0, fmt.Errorf("section %q raw offset 0x%x out of file bounds", sec.name, off)
			}
			return off, nil
		}
	}
	return 0, fmt.Errorf("RVA 0x%x (size 0x%x) not backed by file data", rva, size)
}

func (h *peHeaders) sliceRVA(rva, size uint32) ([]byte, error) {
	off, err := h.rvaToOffset(rva, size)
	if err != nil {
		return nil, err
	}
	return h.data[int(off) : int(off)+int(size)], nil
}

func (h *peHeaders) u16RVA(rva uint32) (uint16, error) {
	b, err := h.sliceRVA(rva, 2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b), nil
}

func (h *peHeaders) u32RVA(rva uint32) (uint32, error) {
	b, err := h.sliceRVA(rva, 4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (h *peHeaders) u64RVA(rva uint32) (uint64, error) {
	b, err := h.sliceRVA(rva, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (h *peHeaders) cstrRVA(rva uint32) (string, error) {
	if uint64(rva) >= uint64(h.sizeOfImage) {
		return "", fmt.Errorf("string RVA 0x%x outside image", rva)
	}
	var start, end uint64
	if rva < h.sizeOfHeaders {
		start = uint64(rva)
		end = uint64(h.sizeOfHeaders)
		if end > uint64(len(h.data)) {
			end = uint64(len(h.data))
		}
	} else {
		found := false
		for _, sec := range h.sections {
			if uint64(rva) >= uint64(sec.virtualAddress) &&
				uint64(rva) < uint64(sec.virtualAddress)+uint64(sec.rawSize) {
				start = uint64(sec.rawPointer) + uint64(rva-sec.virtualAddress)
				end = uint64(sec.rawPointer) + uint64(sec.rawSize)
				if end > uint64(len(h.data)) {
					end = uint64(len(h.data))
				}
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("string RVA 0x%x not backed by file data", rva)
		}
	}
	if start >= end || start >= uint64(len(h.data)) {
		return "", fmt.Errorf("string RVA 0x%x out of file bounds", rva)
	}
	i := start
	for i < end && h.data[int(i)] != 0 {
		i++
	}
	if i >= end {
		return "", fmt.Errorf("unterminated string at RVA 0x%x", rva)
	}
	return string(h.data[int(start):int(i)]), nil
}

func virtualAllocRaw(wp *winProcs, addr, size, allocType, protect uintptr) (uintptr, syscall.Errno) {
	r1, _, errno := syscall.SyscallN(wp.virtualAlloc, addr, size, allocType, protect)
	return r1, errno
}

func allocateImage(wp *winProcs, h *peHeaders) (uintptr, error) {
	size := uintptr(h.sizeOfImage)
	preferred := uintptr(h.imageBase)
	var preferredErr syscall.Errno
	preferredTried := preferred != 0 && preferred&0xffff == 0
	if preferredTried {
		base, errno := virtualAllocRaw(wp, preferred, size, memCommit|memReserve, pageReadWrite)
		if base != 0 {
			return base, nil
		}
		preferredErr = errno
	}
	base, errno := virtualAllocRaw(wp, 0, size, memCommit|memReserve, pageReadWrite)
	if base == 0 {
		if preferredTried && preferredErr != 0 {
			return 0, fmt.Errorf("VirtualAlloc(0x%x bytes) failed: preferred base 0x%x: %v; fallback: %v",
				size, preferred, preferredErr, win32Error("VirtualAlloc", errno))
		}
		return 0, win32Error(fmt.Sprintf("VirtualAlloc(0x%x bytes)", size), errno)
	}
	return base, nil
}

func freeImage(wp *winProcs, base uintptr) {
	if base == 0 {
		return
	}
	syscall.SyscallN(wp.virtualFree, base, 0, memRelease)
}

func writeProcessMemory(wp *winProcs, addr uintptr, src []byte) error {
	if len(src) == 0 {
		return nil
	}
	var written uintptr
	r1, _, errno := syscall.SyscallN(wp.writeProcessMemory,
		currentProcessHandle,
		addr,
		uintptr(unsafe.Pointer(&src[0])),
		uintptr(len(src)),
		uintptr(unsafe.Pointer(&written)),
	)
	runtime.KeepAlive(src)
	if r1 == 0 {
		return win32Error(fmt.Sprintf("WriteProcessMemory(0x%x, %d bytes)", addr, len(src)), errno)
	}
	if written != uintptr(len(src)) {
		return fmt.Errorf("WriteProcessMemory at 0x%x wrote %d of %d bytes", addr, written, len(src))
	}
	return nil
}

func readProcessMemory(wp *winProcs, addr uintptr, dst []byte) error {
	if len(dst) == 0 {
		return nil
	}
	var read uintptr
	r1, _, errno := syscall.SyscallN(wp.readProcessMemory,
		currentProcessHandle,
		addr,
		uintptr(unsafe.Pointer(&dst[0])),
		uintptr(len(dst)),
		uintptr(unsafe.Pointer(&read)),
	)
	runtime.KeepAlive(dst)
	if r1 == 0 {
		return win32Error(fmt.Sprintf("ReadProcessMemory(0x%x, %d bytes)", addr, len(dst)), errno)
	}
	if read != uintptr(len(dst)) {
		return fmt.Errorf("ReadProcessMemory at 0x%x read %d of %d bytes", addr, read, len(dst))
	}
	return nil
}

func protectMemory(wp *winProcs, addr, size, newProtect uintptr) error {
	var oldProtect uint32
	r1, _, errno := syscall.SyscallN(wp.virtualProtect,
		addr,
		size,
		newProtect,
		uintptr(unsafe.Pointer(&oldProtect)),
	)
	runtime.KeepAlive(&oldProtect)
	if r1 == 0 {
		return win32Error(fmt.Sprintf("VirtualProtect(0x%x, 0x%x, 0x%x)", addr, size, newProtect), errno)
	}
	return nil
}

func loadLibraryW(wp *winProcs, name string) (uintptr, error) {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("LoadLibraryW(%q): %w", name, err)
	}
	handle, _, errno := syscall.SyscallN(wp.loadLibraryW, uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
	if handle == 0 {
		return 0, win32Error(fmt.Sprintf("LoadLibraryW(%q)", name), errno)
	}
	return handle, nil
}

func getProcAddressByName(wp *winProcs, module uintptr, name string) (uintptr, error) {
	ptr, err := syscall.BytePtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("GetProcAddress(%q): %w", name, err)
	}
	addr, _, errno := syscall.SyscallN(wp.getProcAddress, module, uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
	if addr == 0 {
		return 0, win32Error(fmt.Sprintf("GetProcAddress(%q)", name), errno)
	}
	return addr, nil
}

func getProcAddressByOrdinal(wp *winProcs, module uintptr, ordinal uint16) (uintptr, error) {
	addr, _, errno := syscall.SyscallN(wp.getProcAddress, module, uintptr(ordinal))
	if addr == 0 {
		return 0, win32Error(fmt.Sprintf("GetProcAddress(ordinal %d)", ordinal), errno)
	}
	return addr, nil
}

func loadImportModule(wp *winProcs, name string) (uintptr, error) {
	handle, err := loadLibraryW(wp, name)
	if err == nil {
		return handle, nil
	}
	lower := strings.ToLower(name)
	var fallback string
	switch {
	case strings.HasPrefix(lower, "api-ms-win-crt-"):
		fallback = "ucrtbase.dll"
	case strings.HasPrefix(lower, "api-ms-win-core-"):
		fallback = "kernel32.dll"
	}
	if fallback == "" {
		return 0, fmt.Errorf("opus in-memory loader: import %q: %w", name, err)
	}
	fallbackHandle, fallbackErr := loadLibraryW(wp, fallback)
	if fallbackErr != nil {
		return 0, fmt.Errorf("opus in-memory loader: import %q: %v; fallback %q: %w", name, err, fallback, fallbackErr)
	}
	return fallbackHandle, nil
}

func applyRelocations(wp *winProcs, h *peHeaders, base uintptr) error {
	dir := h.dirs[5]
	if dir.rva == 0 || dir.size == 0 {
		return nil
	}
	relocData, err := h.sliceRVA(dir.rva, dir.size)
	if err != nil {
		return fmt.Errorf("relocation directory: %w", err)
	}
	delta := uint64(base) - h.imageBase
	for pos := uint64(0); pos < uint64(len(relocData)); {
		if uint64(len(relocData))-pos < 8 {
			return fmt.Errorf("truncated relocation block header at 0x%x", pos)
		}
		blockVA := uint64(binary.LittleEndian.Uint32(relocData[pos : pos+4]))
		blockSize := uint64(binary.LittleEndian.Uint32(relocData[pos+4 : pos+8]))
		if blockSize < 8 || blockSize%2 != 0 || pos+blockSize > uint64(len(relocData)) {
			return fmt.Errorf("invalid relocation block at 0x%x: size=0x%x", pos, blockSize)
		}
		entryCount := (blockSize - 8) / 2
		for i := uint64(0); i < entryCount; i++ {
			entryPos := pos + 8 + i*2
			entry := binary.LittleEndian.Uint16(relocData[entryPos : entryPos+2])
			relType := entry >> 12
			targetRVA := blockVA + uint64(entry&0x0fff)
			if relType == imageRelBasedAbsolute {
				continue
			}
			switch relType {
			case imageRelBasedDir64:
				if targetRVA+8 > uint64(h.sizeOfImage) {
					return fmt.Errorf("relocation target RVA 0x%x outside image", targetRVA)
				}
				targetAddr := base + uintptr(targetRVA)
				var buf [8]byte
				if err := readProcessMemory(wp, targetAddr, buf[:]); err != nil {
					return fmt.Errorf("read relocation at RVA 0x%x: %w", targetRVA, err)
				}
				value := binary.LittleEndian.Uint64(buf[:]) + delta
				binary.LittleEndian.PutUint64(buf[:], value)
				if err := writeProcessMemory(wp, targetAddr, buf[:]); err != nil {
					return fmt.Errorf("write relocation at RVA 0x%x: %w", targetRVA, err)
				}
			case imageRelBasedHighLow:
				if targetRVA+4 > uint64(h.sizeOfImage) {
					return fmt.Errorf("relocation target RVA 0x%x outside image", targetRVA)
				}
				targetAddr := base + uintptr(targetRVA)
				var buf [4]byte
				if err := readProcessMemory(wp, targetAddr, buf[:]); err != nil {
					return fmt.Errorf("read relocation at RVA 0x%x: %w", targetRVA, err)
				}
				value := binary.LittleEndian.Uint32(buf[:]) + uint32(delta)
				binary.LittleEndian.PutUint32(buf[:], value)
				if err := writeProcessMemory(wp, targetAddr, buf[:]); err != nil {
					return fmt.Errorf("write relocation at RVA 0x%x: %w", targetRVA, err)
				}
			default:
				return fmt.Errorf("unsupported relocation type %d at RVA 0x%x", relType, targetRVA)
			}
		}
		pos += blockSize
	}
	return nil
}

func resolveImports(wp *winProcs, h *peHeaders, base uintptr) error {
	dir := h.dirs[1]
	if dir.rva == 0 || dir.size == 0 {
		return nil
	}
	impData, err := h.sliceRVA(dir.rva, dir.size)
	if err != nil {
		return fmt.Errorf("import directory: %w", err)
	}
	modules := make(map[string]uintptr)
	for pos := 0; pos+20 <= len(impData); pos += 20 {
		desc := impData[pos : pos+20]
		origFirstThunk := binary.LittleEndian.Uint32(desc[0:4])
		nameRVA := binary.LittleEndian.Uint32(desc[12:16])
		firstThunk := binary.LittleEndian.Uint32(desc[16:20])
		if origFirstThunk == 0 && nameRVA == 0 && firstThunk == 0 {
			break
		}
		if nameRVA == 0 || firstThunk == 0 {
			return fmt.Errorf("invalid import descriptor #%d", pos/20)
		}
		dllName, err := h.cstrRVA(nameRVA)
		if err != nil {
			return fmt.Errorf("import descriptor #%d name: %w", pos/20, err)
		}
		module, ok := modules[dllName]
		if !ok {
			module, err = loadImportModule(wp, dllName)
			if err != nil {
				return err
			}
			modules[dllName] = module
		}
		thunkRVA := origFirstThunk
		if thunkRVA == 0 {
			thunkRVA = firstThunk
		}
		for idx := uint64(0); ; idx++ {
			if idx > 0x10000 {
				return fmt.Errorf("import %q: too many thunks", dllName)
			}
			thunkSlotRVA := uint64(thunkRVA) + idx*8
			if thunkSlotRVA+8 > uint64(h.sizeOfImage) || thunkSlotRVA > 0xffffffff {
				return fmt.Errorf("import %q thunk %d RVA out of range", dllName, idx)
			}
			thunk, err := h.u64RVA(uint32(thunkSlotRVA))
			if err != nil {
				return fmt.Errorf("import %q thunk %d: %w", dllName, idx, err)
			}
			if thunk == 0 {
				break
			}
			var procAddr uintptr
			if thunk&(uint64(1)<<63) != 0 {
				ordinal := uint16(thunk & 0xffff)
				procAddr, err = getProcAddressByOrdinal(wp, module, ordinal)
				if err != nil {
					return fmt.Errorf("opus in-memory loader: import %q ordinal %d: %w", dllName, ordinal, err)
				}
			} else {
				if thunk > 0xffffffff-2 {
					return fmt.Errorf("import %q thunk %d RVA 0x%x out of range", dllName, idx, thunk)
				}
				procName, err := h.cstrRVA(uint32(thunk) + 2)
				if err != nil {
					return fmt.Errorf("import %q thunk %d name: %w", dllName, idx, err)
				}
				procAddr, err = getProcAddressByName(wp, module, procName)
				if err != nil {
					return fmt.Errorf("opus in-memory loader: import %q!%s: %w", dllName, procName, err)
				}
			}
			iatRVA := uint64(firstThunk) + idx*8
			if iatRVA+8 > uint64(h.sizeOfImage) {
				return fmt.Errorf("import %q IAT slot %d outside image", dllName, idx)
			}
			var buf [8]byte
			binary.LittleEndian.PutUint64(buf[:], uint64(procAddr))
			if err := writeProcessMemory(wp, base+uintptr(iatRVA), buf[:]); err != nil {
				return fmt.Errorf("import %q IAT slot %d: %w", dllName, idx, err)
			}
		}
	}
	return nil
}

func resolveExports(h *peHeaders, base uintptr) (opusAPI, error) {
	var api opusAPI
	dir := h.dirs[0]
	if dir.rva == 0 || dir.size < 40 {
		return api, fmt.Errorf("export directory missing or too small")
	}
	exp, err := h.sliceRVA(dir.rva, 40)
	if err != nil {
		return api, fmt.Errorf("export directory: %w", err)
	}
	numFuncs := binary.LittleEndian.Uint32(exp[20:24])
	numNames := binary.LittleEndian.Uint32(exp[24:28])
	addrFuncs := binary.LittleEndian.Uint32(exp[28:32])
	addrNames := binary.LittleEndian.Uint32(exp[32:36])
	addrOrds := binary.LittleEndian.Uint32(exp[36:40])
	if numFuncs == 0 || numNames == 0 || numNames > 0x10000 {
		return api, fmt.Errorf("invalid export table counts: functions=%d names=%d", numFuncs, numNames)
	}
	wanted := map[string]*uintptr{
		"opus_encoder_create":  &api.encoderCreate,
		"opus_encode":          &api.encode,
		"opus_encoder_destroy": &api.encoderDestroy,
	}
	for i := uint64(0); i < uint64(numNames); i++ {
		nameRVA64 := uint64(addrNames) + i*4
		if nameRVA64+4 > uint64(h.sizeOfImage) {
			return api, fmt.Errorf("export name pointer %d outside image", i)
		}
		nameRVA, err := h.u32RVA(uint32(nameRVA64))
		if err != nil {
			return api, fmt.Errorf("export name pointer %d: %w", i, err)
		}
		name, err := h.cstrRVA(nameRVA)
		if err != nil {
			return api, fmt.Errorf("export name %d: %w", i, err)
		}
		dst, ok := wanted[name]
		if !ok {
			continue
		}
		ordSlotRVA64 := uint64(addrOrds) + i*2
		if ordSlotRVA64+2 > uint64(h.sizeOfImage) {
			return api, fmt.Errorf("export ordinal slot for %q outside image", name)
		}
		ordIndex, err := h.u16RVA(uint32(ordSlotRVA64))
		if err != nil {
			return api, fmt.Errorf("export ordinal for %q: %w", name, err)
		}
		if uint32(ordIndex) >= numFuncs {
			return api, fmt.Errorf("export %q ordinal index %d out of range (%d functions)", name, ordIndex, numFuncs)
		}
		funcSlotRVA64 := uint64(addrFuncs) + uint64(ordIndex)*4
		if funcSlotRVA64+4 > uint64(h.sizeOfImage) {
			return api, fmt.Errorf("export address slot for %q outside image", name)
		}
		funcRVA, err := h.u32RVA(uint32(funcSlotRVA64))
		if err != nil {
			return api, fmt.Errorf("export address for %q: %w", name, err)
		}
		if funcRVA == 0 || uint64(funcRVA) >= uint64(h.sizeOfImage) {
			return api, fmt.Errorf("export %q has invalid RVA 0x%x", name, funcRVA)
		}
		if uint64(funcRVA) >= uint64(dir.rva) && uint64(funcRVA) < uint64(dir.rva)+uint64(dir.size) {
			return api, fmt.Errorf("export %q is a forwarder, which is unsupported", name)
		}
		*dst = base + uintptr(funcRVA)
	}
	var missing []string
	for name, dst := range wanted {
		if *dst == 0 {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return api, fmt.Errorf("missing required exports: %s", strings.Join(missing, ", "))
	}
	return api, nil
}

func sectionProtection(characteristics uint32) uintptr {
	exec := characteristics&imageScnMemExecute != 0
	read := characteristics&imageScnMemRead != 0
	write := characteristics&imageScnMemWrite != 0
	switch {
	case exec && write:
		return pageExecuteReadWrite
	case exec && read:
		return pageExecuteRead
	case exec:
		return pageExecute
	case write:
		return pageReadWrite
	case read:
		return pageReadOnly
	default:
		return pageNoAccess
	}
}

func protectSections(wp *winProcs, h *peHeaders, base uintptr) error {
	headerProtectSize := uint64(h.sizeOfHeaders)
	for _, sec := range h.sections {
		if uint64(sec.virtualAddress) < headerProtectSize {
			headerProtectSize = uint64(sec.virtualAddress)
		}
	}
	if headerProtectSize > 0 {
		if err := protectMemory(wp, base, uintptr(headerProtectSize), pageReadOnly); err != nil {
			return fmt.Errorf("protect headers: %w", err)
		}
	}
	for _, sec := range h.sections {
		size := uint64(sec.virtualSize)
		if uint64(sec.rawSize) > size {
			size = uint64(sec.rawSize)
		}
		if size == 0 {
			continue
		}
		size = alignUp(size, uint64(h.sectionAlign))
		prot := sectionProtection(sec.characteristics)
		if err := protectMemory(wp, base+uintptr(sec.virtualAddress), uintptr(size), prot); err != nil {
			return fmt.Errorf("protect section %q (RVA 0x%x): %w", sec.name, sec.virtualAddress, err)
		}
	}
	return nil
}

func callDLLMain(h *peHeaders, base uintptr) error {
	if h.entryPoint == 0 {
		return nil
	}
	r1, _, _ := syscall.SyscallN(base+uintptr(h.entryPoint), base, dllProcessAttach, 0)
	if uint32(r1) == 0 {
		return fmt.Errorf("DllMain(DLL_PROCESS_ATTACH) returned FALSE")
	}
	return nil
}

// loadEmbeddedOpus maps the embedded opus.dll image into memory and resolves
// the exported functions used by Encoder. No file is written to disk.
func loadEmbeddedOpus() (opusAPI, uintptr, error) {
	var api opusAPI
	wp, err := loadWinProcs()
	if err != nil {
		return api, 0, fmt.Errorf("opus in-memory loader: %w", err)
	}
	h, err := parsePE(opusDLLBytes)
	if err != nil {
		return api, 0, fmt.Errorf("opus in-memory loader: parse PE: %w", err)
	}
	base, err := allocateImage(wp, h)
	if err != nil {
		return api, 0, fmt.Errorf("opus in-memory loader: %w", err)
	}
	fail := func(format string, args ...interface{}) (opusAPI, uintptr, error) {
		freeImage(wp, base)
		return api, 0, fmt.Errorf("opus in-memory loader: "+format, args...)
	}

	if err := writeProcessMemory(wp, base, h.data[:h.sizeOfHeaders]); err != nil {
		return fail("copy PE headers: %w", err)
	}
	for _, sec := range h.sections {
		if sec.rawSize == 0 {
			continue
		}
		raw := h.data[int(sec.rawPointer) : int(sec.rawPointer)+int(sec.rawSize)]
		if err := writeProcessMemory(wp, base+uintptr(sec.virtualAddress), raw); err != nil {
			return fail("copy section %q: %w", sec.name, err)
		}
	}
	if err := applyRelocations(wp, h, base); err != nil {
		return fail("%w", err)
	}
	if err := resolveImports(wp, h, base); err != nil {
		return fail("%w", err)
	}
	api, err = resolveExports(h, base)
	if err != nil {
		return fail("%w", err)
	}
	if err := protectSections(wp, h, base); err != nil {
		return fail("%w", err)
	}
	if err := callDLLMain(h, base); err != nil {
		return fail("%w", err)
	}
	return api, base, nil
}
