package core

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Sensor là một số đo phần cứng: nhiệt độ, quạt, điện áp...
type Sensor struct {
	Device string  `json:"device"`
	Name   string  `json:"name"`
	Kind   string  `json:"kind"` // temp | fan | volt | power | load | clock
	Value  float64 `json:"value"`
}

type lhmNode struct {
	Text     string
	Value    string
	Children []lhmNode
}

var lhmUnits = map[string]string{"°C": "temp", "RPM": "fan", "V": "volt", "W": "power", "%": "load", "MHz": "clock"}

// ParseLHM đọc data.json do máy chủ web của LibreHardwareMonitor cung cấp. Cây
// có dạng: máy > thiết bị > (chip con) > nhóm số đo > số đo.
func ParseLHM(b []byte) ([]Sensor, error) {
	var root lhmNode
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	out := []Sensor{}
	var walk func(n lhmNode, path []string, depth int)
	walk = func(n lhmNode, path []string, depth int) {
		if depth > 12 || len(out) > 2000 {
			return
		}
		if len(n.Children) == 0 {
			if v, kind, ok := parseReading(n.Value); ok && len(path) >= 2 {
				// path: ..., thiết bị, nhóm. Bỏ nhóm, lấy tên thiết bị gần nhất.
				out = append(out, Sensor{path[len(path)-2], n.Text, kind, v})
			}
			return
		}
		for _, c := range n.Children {
			walk(c, append(path[:len(path):len(path)], n.Text), depth+1)
		}
	}
	walk(root, nil, 0)
	if len(out) == 0 {
		return nil, fmt.Errorf("không có số đo nào")
	}
	return out, nil
}

// parseReading: "1.234,5 RPM" hay "45.0 °C", dấu thập phân tùy ngôn ngữ máy.
func parseReading(s string) (float64, string, bool) {
	i := strings.LastIndexAny(s, " \u00a0")
	if i < 0 {
		return 0, "", false
	}
	kind, ok := lhmUnits[strings.TrimSpace(strings.Trim(s[i:], "\u00a0"))]
	if !ok {
		return 0, "", false
	}
	num := strings.NewReplacer(" ", "", "\u00a0", "").Replace(s[:i])
	if c, d := strings.LastIndexByte(num, ','), strings.LastIndexByte(num, '.'); c > d {
		num = strings.ReplaceAll(strings.ReplaceAll(num, ".", ""), ",", ".")
	} else {
		num = strings.ReplaceAll(num, ",", "")
	}
	v, err := strconv.ParseFloat(num, 64)
	return v, kind, err == nil
}

// GPUInstance tách tên bộ đếm "pid_12_luid_0x0_0xD3B4_phys_0_eng_1_engtype_3D".
func GPUInstance(name string) (luid, engine string, ok bool) {
	_, rest, ok := strings.Cut(strings.ToLower(name), "luid_")
	if !ok {
		return "", "", false
	}
	luid, tail, _ := strings.Cut(rest, "_phys_")
	_, eng, has := strings.Cut(tail, "_eng_")
	if has {
		engine, _, _ = strings.Cut(eng, "_")
	}
	return luid, engine, luid != ""
}
