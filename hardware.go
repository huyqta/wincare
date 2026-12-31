//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"wincare/core"
)

// Thông tin ít thay đổi lấy một lần qua CIM rồi lưu đệm. Mỗi truy vấn độc lập:
// máy nào thiếu lớp nào thì trường đó rỗng, không làm hỏng cả bảng.
const hwScript = `
function G($c,$n='root/cimv2'){ Get-CimInstance -ClassName $c -Namespace $n }
$cs=G Win32_ComputerSystem; $os=G Win32_OperatingSystem; $bb=G Win32_BaseBoard; $bi=G Win32_BIOS
$r=[ordered]@{
 system=@{maker=$cs.Manufacturer;model=$cs.Model;os=$os.Caption;build=$os.BuildNumber;arch=$os.OSArchitecture}
 board=@{maker=$bb.Manufacturer;model=$bb.Product;bios=$bi.SMBIOSBIOSVersion;biosDate=if($bi.ReleaseDate){$bi.ReleaseDate.ToString('yyyy-MM-dd')}}
 cpu=@(G Win32_Processor|%{@{name=$_.Name;cores=$_.NumberOfCores;threads=$_.NumberOfLogicalProcessors;mhz=$_.MaxClockSpeed}})
 gpu=@(G Win32_VideoController|%{@{name=$_.Name;driver=$_.DriverVersion;date=if($_.DriverDate){$_.DriverDate.ToString('yyyy-MM-dd')}}})
 ram=@(G Win32_PhysicalMemory|%{@{slot=$_.DeviceLocator;bytes=[string]$_.Capacity;mhz=$_.ConfiguredClockSpeed;maker=$_.Manufacturer;part=("$($_.PartNumber)").Trim()}})
 disks=@(Get-PhysicalDisk|%{ $c=$_|Get-StorageReliabilityCounter
   @{num=[string]$_.DeviceId;name=$_.FriendlyName;media=[string]$_.MediaType;bus=[string]$_.BusType;health=[string]$_.HealthStatus;bytes=[string]$_.Size
     temp=$c.Temperature;wear=$c.Wear;hours=$c.PowerOnHours;readErr=$c.ReadErrorsUncorrected;writeErr=$c.WriteErrorsUncorrected}})
 battery=$null
 problems=@(G Win32_PnPEntity|?{$_.ConfigManagerErrorCode -ne 0 -and $_.ConfigManagerErrorCode -ne 45}|%{@{name=if($_.Name){$_.Name}else{$_.DeviceID};code=$_.ConfigManagerErrorCode}})
}
$full=(G BatteryFullChargedCapacity 'root/wmi'|select -First 1).FullChargedCapacity
if($full){
 $b=G Win32_Battery|select -First 1
 $design=(Get-WmiObject -Namespace root/wmi -Class BatteryStaticData|select -First 1).DesignedCapacity
 $cycle=(G BatteryCycleCount 'root/wmi'|select -First 1).CycleCount
 $r.battery=@{full=$full;design=$design;cycles=$cycle;charge=$b.EstimatedChargeRemaining}
}
$r|ConvertTo-Json -Depth 5 -Compress`

var hw struct {
	sync.Mutex
	data json.RawMessage
}

func hardware(refresh bool) (json.RawMessage, error) {
	hw.Lock()
	defer hw.Unlock()
	if hw.data != nil && !refresh {
		return hw.data, nil
	}
	var raw json.RawMessage
	if err := powershell(hwScript, 60*time.Second, &raw); err != nil {
		return nil, fmt.Errorf("PowerShell không trả về kết quả (%v). Bấm Đọc lại để thử lần nữa", err)
	}
	hw.data = raw
	return raw, nil
}

type drive struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	FS    string `json:"fs"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
	Fixed bool   `json:"fixed"`
	Sys   bool   `json:"system"`
	Cloud bool   `json:"cloud"` // ổ ảo của Google Drive, OneDrive...
}

func drives() []drive {
	out := []drive{}
	mask, _ := windows.GetLogicalDrives()
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		p := string(rune('A'+i)) + `:\`
		u, _ := windows.UTF16PtrFromString(p)
		t := windows.GetDriveType(u)
		if t != windows.DRIVE_FIXED && t != windows.DRIVE_REMOVABLE {
			continue
		}
		d := drive{Path: p, Fixed: t == windows.DRIVE_FIXED, Sys: p[0] == winDir[0]}
		if windows.GetDiskFreeSpaceEx(u, nil, &d.Total, &d.Free) != nil || d.Total == 0 {
			continue // đầu đọc thẻ trống
		}
		var label, fs [261]uint16
		if windows.GetVolumeInformation(u, &label[0], 261, nil, nil, nil, &fs[0], 261) == nil {
			d.Label, d.FS = windows.UTF16ToString(label[:]), windows.UTF16ToString(fs[:])
		}
		disk, mounted := hasExtents(p), isMounted(u)
		d.Cloud = core.IsCloudDrive(d.Label, d.Sys, disk, mounted)
		logOnce("ổ %s nhãn %q, %s, loại %d, trên ổ thật: %v, có volume: %v, trên mây: %v", p, d.Label, d.FS, t, disk, mounted, d.Cloud)
		out = append(out, d)
	}
	return out
}

// hasExtents hỏi volume nằm trên vùng nào của ổ cứng nào.
func hasExtents(p string) bool {
	h, err := openDevice(`\\.\`+p[:2], 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	const volumeDiskExtents = 0x560000
	b := make([]byte, 1024)
	n, err := ioctl(h, volumeDiskExtents, nil, b)
	return (err == nil || errors.Is(err, windows.ERROR_MORE_DATA)) && n >= 4 && binary.LittleEndian.Uint32(b) > 0
}

func isMounted(root *uint16) bool {
	var name [64]uint16
	return windows.GetVolumeNameForVolumeMountPoint(root, &name[0], uint32(len(name))) == nil
}

// ---------- Tiến trình ----------

type proc struct {
	Name  string  `json:"name"`
	Count int     `json:"count"`
	CPU   float64 `json:"cpu"`
	RAM   int64   `json:"ram"`
}

var procMeter cpuMeter

func processes(ncpu int) ([]proc, error) {
	ps, err := snapshot()
	if err != nil {
		return nil, err
	}
	cpu, group := procMeter.measure(ps, ncpu), map[string]*proc{}
	for _, p := range ps {
		g := group[p.name]
		if g == nil {
			g = &proc{Name: p.name}
			group[p.name] = g
		}
		g.Count++
		g.RAM += p.ram
		g.CPU += cpu[p.pid]
	}
	out := make([]proc, 0, len(group))
	for _, g := range group {
		out = append(out, *g)
	}
	return out, nil
}
