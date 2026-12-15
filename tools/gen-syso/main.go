// Command gen-syso generates native Windows amd64 COFF resource (.syso) files
// embedding sleeklocal.ico, VS_VERSIONINFO metadata, and an asInvoker Windows manifest
// using 100% pure Go (CGO_ENABLED=0, zero external dependencies).
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	rtIcon      uint32 = 3
	rtGroupIcon uint32 = 14
	rtVersion   uint32 = 16
	rtManifest  uint32 = 24

	langEnglishUS uint32 = 0x0409

	imageFileMachineAMD64   uint16 = 0x8664
	imageRelAMD64Addr32NB   uint16 = 0x0003
	imageScnCntInitData     uint32 = 0x00000040
	imageScnMemRead         uint32 = 0x40000000
	imageSymClassStatic     uint8  = 3
)

type targetSpec struct {
	Dir              string
	Description      string
	OriginalFilename string
	GUI              bool
}

type versionInfo struct {
	Major            uint16
	Minor            uint16
	Patch            uint16
	Build            uint16
	ProductVersion   string
	FileVersion      string
	ProductName      string
	CompanyName      string
	FileDescription  string
	InternalName     string
	OriginalFilename string
	LegalCopyright   string
}

type rsrcLeaf struct {
	TypeID uint32
	NameID uint32
	LangID uint32
	Data   []byte
}

func main() {
	var (
		versionStr string
		iconPath   string
		company    string
		product    string
		copyright  string
		cleanOnly  bool
	)
	flag.StringVar(&versionStr, "version", "0.1.0", "Semantic version (e.g. 0.1.0 or v0.1.0)")
	flag.StringVar(&iconPath, "icon", filepath.Join("internal", "tray", "assets", "sleeklocal.ico"), "Path to multi-size .ico file")
	flag.StringVar(&company, "company", "SleekEngine", "PE CompanyName")
	flag.StringVar(&product, "product", "SleekLocal Press", "PE ProductName")
	flag.StringVar(&copyright, "copyright", "Copyright (c) SleekEngine", "PE LegalCopyright")
	flag.BoolVar(&cleanOnly, "clean", false, "Remove generated rsrc_windows_amd64.syso files and exit")
	flag.Parse()

	targets := []targetSpec{
		{
			Dir:              filepath.Join("cmd", "slpress"),
			Description:      "SleekLocal Press CLI & MCP Server",
			OriginalFilename: "slpress.exe",
			GUI:              false,
		},
		{
			Dir:              filepath.Join("cmd", "slpressd"),
			Description:      "SleekLocal Press Background Daemon & Tray",
			OriginalFilename: "slpressd.exe",
			GUI:              false,
		},
		{
			Dir:              filepath.Join("cmd", "slpress-desktop"),
			Description:      "SleekLocal Press Desktop",
			OriginalFilename: "slpress-desktop.exe",
			GUI:              true,
		},
	}

	if cleanOnly {
		for _, t := range targets {
			p := filepath.Join(t.Dir, "rsrc_windows_amd64.syso")
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				fatalf("remove %s: %v", p, err)
			}
		}
		fmt.Println("Cleaned generated .syso files.")
		return
	}

	major, minor, patch, build, cleanVer, err := parseSemVer(versionStr)
	if err != nil {
		fatalf("invalid version %q: %v", versionStr, err)
	}

	icoBytes, err := os.ReadFile(iconPath)
	if err != nil {
		fatalf("read icon %s: %v", iconPath, err)
	}

	for _, t := range targets {
		vi := versionInfo{
			Major:            major,
			Minor:            minor,
			Patch:            patch,
			Build:            build,
			ProductVersion:   cleanVer,
			FileVersion:      fmt.Sprintf("%d.%d.%d.%d", major, minor, patch, build),
			ProductName:      product,
			CompanyName:      company,
			FileDescription:  t.Description,
			InternalName:     t.OriginalFilename,
			OriginalFilename: t.OriginalFilename,
			LegalCopyright:   copyright,
		}
		sysoBytes, err := buildSyso(icoBytes, vi, buildManifestXML(t.OriginalFilename, t.Description, vi.FileVersion, t.GUI))
		if err != nil {
			fatalf("build syso for %s: %v", t.Dir, err)
		}
		outPath := filepath.Join(t.Dir, "rsrc_windows_amd64.syso")
		if err := os.WriteFile(outPath, sysoBytes, 0o644); err != nil {
			fatalf("write %s: %v", outPath, err)
		}
		fmt.Printf("Generated %s (%d bytes, version=%s, desc=%q)\n", outPath, len(sysoBytes), cleanVer, t.Description)
	}
}

func parseSemVer(raw string) (major, minor, patch, build uint16, clean string, err error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return 0, 0, 0, 0, "", fmt.Errorf("empty version")
	}
	clean = s
	core := s
	if idx := strings.IndexAny(core, "-+"); idx >= 0 {
		core = core[:idx]
	}
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 4 {
		return 0, 0, 0, 0, "", fmt.Errorf("expected major.minor[.patch[.build]]")
	}
	nums := make([]uint16, 4)
	for i, p := range parts {
		n, convErr := strconv.ParseUint(p, 10, 16)
		if convErr != nil {
			return 0, 0, 0, 0, "", fmt.Errorf("component %q: %w", p, convErr)
		}
		nums[i] = uint16(n)
	}
	return nums[0], nums[1], nums[2], nums[3], clean, nil
}

func buildSyso(icoBytes []byte, vi versionInfo, manifestXML []byte) ([]byte, error) {
	leaves, err := iconLeavesFromICO(icoBytes)
	if err != nil {
		return nil, err
	}
	leaves = append(leaves, rsrcLeaf{
		TypeID: rtVersion,
		NameID: 1,
		LangID: langEnglishUS,
		Data:   buildVersionInfoResource(vi),
	})
	if len(manifestXML) > 0 {
		leaves = append(leaves, rsrcLeaf{
			TypeID: rtManifest,
			NameID: 1,
			LangID: langEnglishUS,
			Data:   manifestXML,
		})
	}
	rsrcData, relocOffsets := buildRsrcSection(leaves)
	return wrapCOFFAMD64(rsrcData, relocOffsets), nil
}

func iconLeavesFromICO(ico []byte) ([]rsrcLeaf, error) {
	if len(ico) < 6 {
		return nil, fmt.Errorf("ico too small (%d bytes)", len(ico))
	}
	reserved := binary.LittleEndian.Uint16(ico[0:2])
	typ := binary.LittleEndian.Uint16(ico[2:4])
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if reserved != 0 || typ != 1 || count <= 0 {
		return nil, fmt.Errorf("invalid ico header (reserved=%d type=%d count=%d)", reserved, typ, count)
	}
	if len(ico) < 6+count*16 {
		return nil, fmt.Errorf("truncated ico directory")
	}

	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(count))

	leaves := make([]rsrcLeaf, 0, count+1)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		entry := ico[off : off+16]
		bytesInRes := binary.LittleEndian.Uint32(entry[8:12])
		imgOffset := binary.LittleEndian.Uint32(entry[12:16])
		if uint64(imgOffset)+uint64(bytesInRes) > uint64(len(ico)) || bytesInRes == 0 {
			return nil, fmt.Errorf("ico image #%d out of bounds (off=%d len=%d file=%d)", i+1, imgOffset, bytesInRes, len(ico))
		}
		imgData := append([]byte(nil), ico[imgOffset:imgOffset+bytesInRes]...)
		iconID := uint32(i + 1)
		leaves = append(leaves, rsrcLeaf{
			TypeID: rtIcon,
			NameID: iconID,
			LangID: langEnglishUS,
			Data:   imgData,
		})
		// GRPICONDIRENTRY: first 12 bytes of ICONDIRENTRY + uint16 icon resource ID.
		grp.Write(entry[:12])
		_ = binary.Write(&grp, binary.LittleEndian, uint16(iconID))
	}

	leaves = append(leaves, rsrcLeaf{
		TypeID: rtGroupIcon,
		NameID: 1,
		LangID: langEnglishUS,
		Data:   grp.Bytes(),
	})
	return leaves, nil
}

func buildVersionInfoResource(vi versionInfo) []byte {
	var fixed bytes.Buffer
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0xFEEF04BD)) // dwSignature
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00010000)) // dwStrucVersion
	_ = binary.Write(&fixed, binary.LittleEndian, (uint32(vi.Major)<<16)|uint32(vi.Minor))
	_ = binary.Write(&fixed, binary.LittleEndian, (uint32(vi.Patch)<<16)|uint32(vi.Build))
	_ = binary.Write(&fixed, binary.LittleEndian, (uint32(vi.Major)<<16)|uint32(vi.Minor))
	_ = binary.Write(&fixed, binary.LittleEndian, (uint32(vi.Patch)<<16)|uint32(vi.Build))
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x0000003F)) // dwFileFlagsMask
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwFileFlags
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00040004)) // dwFileOS = VOS_NT_WINDOWS32
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000001)) // dwFileType = VFT_APP
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwFileSubtype
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwFileDateMS
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwFileDateLS

	kvPairs := [][2]string{
		{"CompanyName", vi.CompanyName},
		{"FileDescription", vi.FileDescription},
		{"FileVersion", vi.FileVersion},
		{"InternalName", vi.InternalName},
		{"LegalCopyright", vi.LegalCopyright},
		{"OriginalFilename", vi.OriginalFilename},
		{"ProductName", vi.ProductName},
		{"ProductVersion", vi.ProductVersion},
	}
	var stringChildren [][]byte
	for _, kv := range kvPairs {
		valU16 := encodeUTF16Z(kv[1])
		// For String nodes, wValueLength is the length in UTF-16 code units (including NUL).
		stringChildren = append(stringChildren, buildVersionNode(kv[0], 1, uint16(len(valU16)/2), valU16, nil))
	}
	stringTable := buildVersionNode("040904B0", 1, 0, nil, stringChildren)
	stringFileInfo := buildVersionNode("StringFileInfo", 1, 0, nil, [][]byte{stringTable})

	var trans bytes.Buffer
	_ = binary.Write(&trans, binary.LittleEndian, uint16(0x0409))
	_ = binary.Write(&trans, binary.LittleEndian, uint16(0x04B0))
	varNode := buildVersionNode("Translation", 0, uint16(trans.Len()), trans.Bytes(), nil)
	varFileInfo := buildVersionNode("VarFileInfo", 1, 0, nil, [][]byte{varNode})

	return buildVersionNode("VS_VERSION_INFO", 0, uint16(fixed.Len()), fixed.Bytes(), [][]byte{stringFileInfo, varFileInfo})
}

func buildVersionNode(key string, nodeType uint16, valueLength uint16, value []byte, children [][]byte) []byte {
	var buf bytes.Buffer
	// Reserve 6-byte header: wLength, wValueLength, wType.
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, valueLength)
	_ = binary.Write(&buf, binary.LittleEndian, nodeType)
	buf.Write(encodeUTF16Z(key))
	pad4(&buf)
	if len(value) > 0 {
		buf.Write(value)
	}
	for _, child := range children {
		pad4(&buf)
		buf.Write(child)
	}
	out := buf.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	return out
}

func encodeUTF16Z(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, (len(u)+1)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(out[i*2:], c)
	}
	return out
}

func pad4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

func buildManifestXML(exeName, description, fileVersion string, gui bool) []byte {
	var extra string
	if gui {
		extra = `
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>`
	} else {
		extra = `
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>`
	}

	name := strings.TrimSuffix(exeName, ".exe")
	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="%s" processorArchitecture="amd64" name="SleekEngine.SleekLocal.%s" type="win32"/>
  <description>%s</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>%s
</assembly>
`, fileVersion, name, xmlEscape(description), extra)
	return []byte(xml)
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;")
	return r.Replace(s)
}

// buildRsrcSection constructs a canonical 3-level Windows PE .rsrc section and returns
// the section bytes alongside the section-relative offsets of every IMAGE_RESOURCE_DATA_ENTRY.OffsetToData
// field requiring an IMAGE_REL_AMD64_ADDR32NB relocation.
func buildRsrcSection(leaves []rsrcLeaf) ([]byte, []uint32) {
	// Group: TypeID -> NameID -> LangID -> leaf
	typeMap := map[uint32]map[uint32]map[uint32]rsrcLeaf{}
	for _, lf := range leaves {
		if typeMap[lf.TypeID] == nil {
			typeMap[lf.TypeID] = map[uint32]map[uint32]rsrcLeaf{}
		}
		if typeMap[lf.TypeID][lf.NameID] == nil {
			typeMap[lf.TypeID][lf.NameID] = map[uint32]rsrcLeaf{}
		}
		typeMap[lf.TypeID][lf.NameID][lf.LangID] = lf
	}

	typeIDs := sortedKeys(typeMap)

	// Calculate directory layout sizes deterministically:
	// [Root dir] -> [Type subdirs] -> [Name subdirs] -> [Data entries] -> [Raw payloads]
	dirSize := func(n int) uint32 { return 16 + uint32(n)*8 }

	rootSize := dirSize(len(typeIDs))
	typeSubdirOff := map[uint32]uint32{}
	cursor := rootSize
	for _, tid := range typeIDs {
		typeSubdirOff[tid] = cursor
		cursor += dirSize(len(typeMap[tid]))
	}

	type nameKey struct {
		tid uint32
		nid uint32
	}
	nameSubdirOff := map[nameKey]uint32{}
	for _, tid := range typeIDs {
		for _, nid := range sortedKeys(typeMap[tid]) {
			nameSubdirOff[nameKey{tid, nid}] = cursor
			cursor += dirSize(len(typeMap[tid][nid]))
		}
	}

	type leafKey struct {
		tid uint32
		nid uint32
		lid uint32
	}
	dataEntryOff := map[leafKey]uint32{}
	var orderedLeaves []rsrcLeaf
	for _, tid := range typeIDs {
		for _, nid := range sortedKeys(typeMap[tid]) {
			for _, lid := range sortedKeys(typeMap[tid][nid]) {
				dataEntryOff[leafKey{tid, nid, lid}] = cursor
				cursor += 16
				orderedLeaves = append(orderedLeaves, typeMap[tid][nid][lid])
			}
		}
	}

	// Align payload start to 4 bytes.
	for cursor%4 != 0 {
		cursor++
	}
	payloadOff := map[leafKey]uint32{}
	for _, lf := range orderedLeaves {
		payloadOff[leafKey{lf.TypeID, lf.NameID, lf.LangID}] = cursor
		cursor += uint32(len(lf.Data))
		for cursor%4 != 0 {
			cursor++
		}
	}

	var buf bytes.Buffer
	writeDirHeader := func(idCount int) {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(&buf, binary.LittleEndian, uint16(idCount))
	}

	// 1. Root directory (Types)
	writeDirHeader(len(typeIDs))
	for _, tid := range typeIDs {
		_ = binary.Write(&buf, binary.LittleEndian, tid)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0x80000000)|typeSubdirOff[tid])
	}

	// 2. Type subdirectories (Name/IDs)
	for _, tid := range typeIDs {
		nids := sortedKeys(typeMap[tid])
		writeDirHeader(len(nids))
		for _, nid := range nids {
			_ = binary.Write(&buf, binary.LittleEndian, nid)
			_ = binary.Write(&buf, binary.LittleEndian, uint32(0x80000000)|nameSubdirOff[nameKey{tid, nid}])
		}
	}

	// 3. Name subdirectories (Languages -> DataEntry)
	for _, tid := range typeIDs {
		for _, nid := range sortedKeys(typeMap[tid]) {
			lids := sortedKeys(typeMap[tid][nid])
			writeDirHeader(len(lids))
			for _, lid := range lids {
				_ = binary.Write(&buf, binary.LittleEndian, lid)
				_ = binary.Write(&buf, binary.LittleEndian, dataEntryOff[leafKey{tid, nid, lid}])
			}
		}
	}

	// 4. Data entries + collect relocation offsets
	var relocOffsets []uint32
	for _, lf := range orderedLeaves {
		lk := leafKey{lf.TypeID, lf.NameID, lf.LangID}
		relocOffsets = append(relocOffsets, uint32(buf.Len()))
		_ = binary.Write(&buf, binary.LittleEndian, payloadOff[lk])
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(lf.Data)))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // CodePage
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // Reserved
	}

	pad4(&buf)
	// 5. Payloads
	for _, lf := range orderedLeaves {
		buf.Write(lf.Data)
		pad4(&buf)
	}

	return buf.Bytes(), relocOffsets
}

func wrapCOFFAMD64(rsrcData []byte, relocOffsets []uint32) []byte {
	const (
		fileHeaderSize = 20
		secHeaderSize  = 40
		relocSize      = 10
	)
	rawDataPtr := uint32(fileHeaderSize + secHeaderSize)
	relocPtr := rawDataPtr + uint32(len(rsrcData))
	symTablePtr := relocPtr + uint32(len(relocOffsets))*relocSize

	var buf bytes.Buffer

	// COFF File Header (20 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, imageFileMachineAMD64)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))           // NumberOfSections
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))           // TimeDateStamp (deterministic)
	_ = binary.Write(&buf, binary.LittleEndian, symTablePtr)         // PointerToSymbolTable
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))           // NumberOfSymbols
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))           // SizeOfOptionalHeader
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))           // Characteristics

	// Section Header: .rsrc (40 bytes)
	var secName [8]byte
	copy(secName[:], ".rsrc")
	buf.Write(secName[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // VirtualSize
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // VirtualAddress
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(rsrcData)))
	_ = binary.Write(&buf, binary.LittleEndian, rawDataPtr)
	_ = binary.Write(&buf, binary.LittleEndian, relocPtr)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // PointerToLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(relocOffsets)))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // NumberOfLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, imageScnCntInitData|imageScnMemRead)

	// Section Raw Data
	buf.Write(rsrcData)

	// Relocations (10 bytes each): IMAGE_REL_AMD64_ADDR32NB targeting symbol 0 (.rsrc)
	for _, off := range relocOffsets {
		_ = binary.Write(&buf, binary.LittleEndian, off)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
		_ = binary.Write(&buf, binary.LittleEndian, imageRelAMD64Addr32NB)
	}

	// Symbol Table: 1 static section symbol `.rsrc` (18 bytes)
	buf.Write(secName[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))           // Value
	_ = binary.Write(&buf, binary.LittleEndian, int16(1))            // SectionNumber (1-based)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))           // Type
	_ = binary.Write(&buf, binary.LittleEndian, imageSymClassStatic) // StorageClass
	_ = binary.Write(&buf, binary.LittleEndian, uint8(0))            // NumberOfAuxSymbols

	// Empty COFF String Table (4 bytes length = 4)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))

	return buf.Bytes()
}

func sortedKeys[V any](m map[uint32]V) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen-syso error: "+format+"\n", args...)
	os.Exit(1)
}
