//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"wincare/core"
)

// ---------- Thiết bị ngoại vi (đọc cây PnP của Windows) ----------

var (
	cfgmgr     = windows.NewLazySystemDLL("cfgmgr32.dll")
	cmListSize = cfgmgr.NewProc("CM_Get_Device_ID_List_SizeW")
	cmList     = cfgmgr.NewProc("CM_Get_Device_ID_ListW")
	cmLocate   = cfgmgr.NewProc("CM_Locate_DevNodeW")
	cmProp     = cfgmgr.NewProc("CM_Get_DevNode_PropertyW")
)

type propKey struct {
	guid windows.GUID
	pid  uint32
}

func pk(guid string, pid uint32) propKey {
	g, err := windows.GUIDFromString(guid)
	if err != nil {
		panic(err)
	}
	return propKey{g, pid}
}

var (
	pName      = pk("{a45c254e-df1c-4efd-8020-67d146a850e0}", 14)
	pDesc      = pk("{a45c254e-df1c-4efd-8020-67d146a850e0}", 2)
	pClass     = pk("{a45c254e-df1c-4efd-8020-67d146a850e0}", 9)
	pMaker     = pk("{a45c254e-df1c-4efd-8020-67d146a850e0}", 13)
	pBusName   = pk("{540b947e-8b40-45bc-a8a2-6a0b894cbda2}", 4)
	pPresent   = pk("{540b947e-8b40-45bc-a8a2-6a0b894cbda2}", 5)
	pContainer = pk("{8c7ed206-3f8a-4827-b3ab-ae9e1faefc6c}", 2)
	pConnected = pk("{83da6326-97a6-4088-9453-a1923f573b29}", 15)
	pArrived   = pk("{83da6326-97a6-4088-9453-a1923f573b29}", 102)
	pRemoved   = pk("{83da6326-97a6-4088-9453-a1923f573b29}", 103)
	pProblem   = pk("{4340a6c5-93fa-4706-972c-7b648008a5a7}", 3)
)

func pnpNodes() ([]core.PnpNode, error) {
	if !findProcs(cmListSize, cmList, cmLocate, cmProp) {
		return nil, errors.New("Windows này không hỗ trợ đọc danh sách thiết bị")
	}
	var n uint32
	if r, _, _ := cmListSize.Call(uintptr(unsafe.Pointer(&n)), 0, 0); r != 0 || n == 0 {
		return nil, fmt.Errorf("không đọc được danh sách thiết bị (mã %d)", r)
	}
	n += 4096 // phòng khi có thiết bị vừa cắm thêm giữa hai lời gọi
	buf := make([]uint16, n)
	if r, _, _ := cmList.Call(0, uintptr(unsafe.Pointer(&buf[0])), uintptr(n), 0); r != 0 {
		return nil, fmt.Errorf("không đọc được danh sách thiết bị (mã %d)", r)
	}
	var out []core.PnpNode
	tmp := make([]byte, 2048)
	for len(buf) > 0 && buf[0] != 0 {
		end := 0
		for end < len(buf) && buf[end] != 0 {
			end++
		}
		idp := &buf[0]
		id := windows.UTF16ToString(buf[:end])
		buf = buf[min(end+1, len(buf)):]
		b, _, _ := strings.Cut(strings.ToUpper(id), `\`)
		if b != "USB" && b != "USBSTOR" && b != "HID" && b != "DISPLAY" && b != "SWD" && !strings.HasPrefix(b, "BTH") && !strings.HasPrefix(b, "WPD") {
			continue
		}
		var dev uint32
		if r, _, _ := cmLocate.Call(uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(idp)), 1); r != 0 { // 1 = kể cả thiết bị đã rút
			continue
		}
		get := func(k propKey) []byte {
			var typ uint32
			size := uint32(len(tmp))
			if r, _, _ := cmProp.Call(uintptr(dev), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&tmp[0])), uintptr(unsafe.Pointer(&size)), 0); r != 0 {
				return nil
			}
			return tmp[:min(int(size), len(tmp))]
		}
		str := func(k propKey) string {
			d := get(k)
			u := make([]uint16, len(d)/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(d[i*2:])
			}
			return strings.TrimSpace(windows.UTF16ToString(u))
		}
		when := func(k propKey) int64 {
			d := get(k)
			if len(d) != 8 {
				return 0
			}
			ft := windows.Filetime{LowDateTime: binary.LittleEndian.Uint32(d), HighDateTime: binary.LittleEndian.Uint32(d[4:])}
			return ft.Nanoseconds() / 1e6
		}
		node := core.PnpNode{ID: id, Name: str(pName), Class: str(pClass), Maker: str(pMaker), BusName: str(pBusName), Arrived: when(pArrived), Removed: when(pRemoved)}
		if node.Name == "" {
			node.Name = str(pDesc)
		}
		if d := get(pContainer); len(d) == 16 {
			node.Container = (*windows.GUID)(unsafe.Pointer(&d[0])).String()
		}
		if d := get(pPresent); len(d) > 0 {
			node.Present = d[0] != 0
		}
		if d := get(pConnected); len(d) > 0 {
			c := d[0] != 0
			node.Connected = &c
		}
		if d := get(pProblem); len(d) == 4 {
			node.Problem = binary.LittleEndian.Uint32(d)
		}
		out = append(out, node)
	}
	return out, nil
}

// ---------- Wi-Fi ----------

var (
	wlan         = windows.NewLazySystemDLL("wlanapi.dll")
	wlanOpen     = wlan.NewProc("WlanOpenHandle")
	wlanClose    = wlan.NewProc("WlanCloseHandle")
	wlanIfaces   = wlan.NewProc("WlanEnumInterfaces")
	wlanProfiles = wlan.NewProc("WlanGetProfileList")
	wlanDelete   = wlan.NewProc("WlanDeleteProfile")
	wlanQueryIf  = wlan.NewProc("WlanQueryInterface")
	wlanFree     = wlan.NewProc("WlanFreeMemory")
)

type wifiNet struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Card   string `json:"card"`
	Active bool   `json:"active"`
	Last   int64  `json:"last"`
	Policy bool   `json:"policy"` // do công ty cài, không tự xóa được
	iface  windows.GUID
}

func wlanHandle() (uintptr, func(), error) {
	none := errors.New("Máy này không có Wi-Fi hoặc dịch vụ Wi-Fi đang tắt")
	if wlan.Load() != nil || !findProcs(wlanOpen, wlanClose, wlanIfaces, wlanProfiles, wlanFree) {
		return 0, nil, none
	}
	var ver uint32
	var h uintptr
	if r, _, _ := wlanOpen.Call(2, 0, uintptr(unsafe.Pointer(&ver)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return 0, nil, none
	}
	return h, func() { wlanClose.Call(h, 0) }, nil
}

func wifiNetworks() ([]wifiNet, error) {
	h, done, err := wlanHandle()
	if err != nil {
		return nil, err
	}
	defer done()
	type iface struct {
		guid  windows.GUID
		desc  [256]uint16
		state uint32
	}
	type profile struct {
		name  [256]uint16
		flags uint32
	}
	var ifs *struct{ n, i uint32 }
	if r, _, _ := wlanIfaces.Call(h, 0, uintptr(unsafe.Pointer(&ifs))); r != 0 || ifs == nil {
		return nil, errors.New("Không đọc được card Wi-Fi")
	}
	defer wlanFree.Call(uintptr(unsafe.Pointer(ifs)))
	last := lastConnected()
	out := []wifiNet{}
	for _, c := range unsafe.Slice((*iface)(unsafe.Add(unsafe.Pointer(ifs), 8)), ifs.n) {
		active := ""
		if c.state == 1 && wlanQueryIf.Find() == nil { // 1 = đã kết nối
			var size uint32
			var p *struct {
				state, mode uint32
				profile     [256]uint16
			}
			if r, _, _ := wlanQueryIf.Call(h, uintptr(unsafe.Pointer(&c.guid)), 7, 0, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&p)), 0); r == 0 && p != nil {
				active = windows.UTF16ToString(p.profile[:])
				wlanFree.Call(uintptr(unsafe.Pointer(p)))
			}
		}
		var ps *struct{ n, i uint32 }
		if r, _, _ := wlanProfiles.Call(h, uintptr(unsafe.Pointer(&c.guid)), 0, uintptr(unsafe.Pointer(&ps))); r != 0 || ps == nil {
			continue
		}
		var mine []wifiNet
		for _, p := range unsafe.Slice((*profile)(unsafe.Add(unsafe.Pointer(ps), 8)), ps.n) {
			n := windows.UTF16ToString(p.name[:])
			mine = append(mine, wifiNet{ID: c.guid.String() + "|" + n, Name: n, Card: windows.UTF16ToString(c.desc[:]), Active: active != "" && n == active,
				Last: last[strings.ToLower(n)], Policy: p.flags&1 != 0, iface: c.guid})
		}
		wlanFree.Call(uintptr(unsafe.Pointer(ps)))
		if c.state == 1 && active == "" { // Windows 11 chặn truy vấn khi tắt quyền vị trí: suy ra từ lần kết nối gần nhất
			best := -1
			for i := range mine {
				if mine[i].Last > 0 && (best < 0 || mine[i].Last > mine[best].Last) {
					best = i
				}
			}
			if best >= 0 {
				mine[best].Active = true
			}
		}
		out = append(out, mine...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return out[i].Last > out[j].Last
	})
	return out, nil
}

// lastConnected đọc lần kết nối gần nhất của từng mạng.
func lastConnected() map[string]int64 {
	out := map[string]int64{}
	const base = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\NetworkList\Profiles`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, base, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return out
	}
	defer k.Close()
	subs, _ := k.ReadSubKeyNames(-1)
	for _, s := range subs {
		p, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\`+s, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := p.GetStringValue("ProfileName")
		b, _, _ := p.GetBinaryValue("DateLastConnected")
		p.Close()
		if len(b) < 16 {
			continue
		}
		w := func(i int) int { return int(binary.LittleEndian.Uint16(b[i*2:])) }
		t := time.Date(w(0), time.Month(w(1)), w(3), w(4), w(5), w(6), 0, time.Local).UnixMilli()
		n := strings.ToLower(name)
		out[n] = max(out[n], t)
	}
	return out
}

func planForgetWifi(id string) ([]action, error) {
	nets, err := wifiNetworks()
	if err != nil {
		return nil, err
	}
	for _, n := range nets {
		if n.ID != id {
			continue
		}
		if n.Policy {
			return nil, errors.New("Mạng này do quản trị viên cài đặt nên không quên được từ đây")
		}
		now := "đã lưu"
		if n.Active {
			now = "đã lưu, đang kết nối"
		}
		return []action{{Title: "Quên mạng Wi-Fi " + n.Name, Where: "Hồ sơ Wi-Fi trên " + n.Card, Before: now, After: "(xóa hồ sơ và mật khẩu đã lưu)",
			Note: "Không hoàn tác được. Muốn dùng lại mạng này bạn phải nhập lại mật khẩu.", run: func() error {
				h, done, err := wlanHandle()
				if err != nil {
					return err
				}
				defer done()
				u, _ := windows.UTF16PtrFromString(n.Name)
				if r, _, _ := wlanDelete.Call(h, uintptr(unsafe.Pointer(&n.iface)), uintptr(unsafe.Pointer(u)), 0); r != 0 {
					if r == uintptr(windows.ERROR_ACCESS_DENIED) && !isAdmin {
						return errAdmin
					}
					return fmt.Errorf("Windows không xóa được mạng này (mã %d)", r)
				}
				return nil
			}}}, nil
	}
	return nil, errors.New("Không tìm thấy mạng này")
}

func devicesInfo() (any, error) {
	nodes, err := pnpNodes()
	if err != nil {
		return nil, err
	}
	logOnce("đọc được %d mục thiết bị", len(nodes))
	r := map[string]any{"devices": core.GroupDevices(nodes), "wifi": []wifiNet{}, "wifiNote": ""}
	if w, err := wifiNetworks(); err == nil {
		r["wifi"] = w
	} else {
		r["wifiNote"] = err.Error()
	}
	return r, nil
}

// ---------- Cảm biến và sự cố phần cứng ----------

// Windows không cho đọc cảm biến bo mạch nếu thiếu driver nhân. WinCare không tự
// cài driver, mà đọc số liệu từ LibreHardwareMonitor nếu bạn đang chạy nó.
func lhmSensors() ([]core.Sensor, string) {
	c := http.Client{Timeout: 1500 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
	if r, err := c.Get("http://127.0.0.1:8085/data.json"); err == nil {
		defer r.Body.Close()
		if b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20)); err == nil && r.StatusCode == 200 {
			if s, err := core.ParseLHM(b); err == nil {
				return s, "LibreHardwareMonitor"
			}
		}
	}
	return []core.Sensor{}, ""
}

// Nhật ký hệ thống 30 ngày: dấu vết thật của phần cứng gặp sự cố.
const healthScript = `
$since=(Get-Date).AddDays(-30)
function E($p,$ids){ $f=@{LogName='System';ProviderName=$p;StartTime=$since}; if($ids){$f.Id=$ids}; Get-WinEvent -FilterHashtable $f -MaxEvents 500 }
function T($list){ $l=@($list|?{$_}); @{n=$l.Count;last=if($l.Count){([DateTimeOffset]$l[0].TimeCreated).ToUnixTimeMilliseconds()}else{0}} }
$whea=@(E 'Microsoft-Windows-WHEA-Logger' $null); $kp=@(E 'Microsoft-Windows-Kernel-Power' 41)
[ordered]@{
 wheaCpu=T ($whea|?{$_.Id -in 18,19}); wheaRam=T ($whea|?{$_.Id -in 46,47}); wheaPcie=T ($whea|?{$_.Id -in 16,17}); wheaOther=T ($whea|?{$_.Id -notin 16,17,18,19,46,47 -and $_.Level -in 1,2,3})
 powerLoss=T ($kp|?{$_.Properties[0].Value -eq 0}); bluescreen=T ($kp|?{$_.Properties[0].Value -ne 0})
 gpuReset=T (E 'Display' 4101); throttle=T (E 'Microsoft-Windows-Kernel-Processor-Power' 37)
 memBad=T (E 'Microsoft-Windows-MemoryDiagnostics-Results' 1102,1202); memOk=T (E 'Microsoft-Windows-MemoryDiagnostics-Results' 1101,1201)
 disk=T (E 'disk' 7,11,51,153)
 zones=@(Get-CimInstance Win32_PerfFormattedData_Counters_ThermalZoneInformation|%{@{name=[string]$_.Name;temp=[math]::Round($_.HighPrecisionTemperature/10-273.15,1)}})
 lights=@(Get-PnpDevice -PresentOnly|?{$_.HardwareID -match 'UP:0059_U:0001'}|%{[string]$_.FriendlyName})
 bright=(Get-CimInstance -Namespace root/wmi -ClassName WmiMonitorBrightness|select -First 1).CurrentBrightness
}|ConvertTo-Json -Depth 4 -Compress`

func healthInfo() (any, error) {
	var raw json.RawMessage
	if err := powershell(healthScript, 60*time.Second, &raw); err != nil {
		return nil, fmt.Errorf("Không đọc được nhật ký hệ thống (%v)", err)
	}
	return raw, nil
}

func sensorsInfo() any {
	s, src := lhmSensors()
	return map[string]any{"source": src, "sensors": s}
}
