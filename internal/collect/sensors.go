package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/gallowforge/vesper/internal/snapshot"
)

// Temperatures come from the kernel's own interfaces, which are the same on
// every board: hwmon chips first (coretemp on Intel, k10temp on AMD, the SoC
// sensor on ARM boards, one chip per NVMe or SATA drive), then the thermal
// zones. A host that has none of them gets no temperature and no error.

// cpuChips are the hwmon names that carry the CPU's temperature, best first.
var cpuChips = []string{"coretemp", "k10temp", "zenpower", "cpu_thermal", "soc_thermal", "cpu"}

// cpuLabels are the inputs of such a chip that stand for the whole package.
var cpuLabels = []string{"Package id 0", "Tctl", "Tdie"}

// cpuZones are the thermal zone types that carry it where no chip does.
var cpuZones = []string{"x86_pkg_temp", "cpu-thermal", "cpu_thermal", "soc-thermal", "soc_thermal"}

// piLimit is where a Raspberry Pi's firmware throttles the CPU. The board's
// sensor states only the point at which it shuts down, which is far too late
// to be told.
const piLimit = 85

type reading struct {
	c      float64
	limit  *float64
	sensor string
}

// readTemps returns the CPU's temperature and the drives'.
func (c *Collector) readTemps() (cpu *reading, drives []snapshot.Sensor) {
	root := c.Root
	chips := hwmonChips(root)

	switch file := c.Cfg.Host.TempFile; {
	case file != "": // the config names the file; its limit is beside it, if there is one
		if v, ok := milli(filepath.Join(root, file)); ok {
			cpu = &reading{c: v, limit: limitBeside(filepath.Join(root, file))}
		}
	default:
		cpu = cpuFromChips(chips)
		if cpu == nil {
			cpu = cpuFromZones(root)
		}
	}
	if cpu != nil {
		switch {
		case c.Cfg.Host.TempLimit > 0:
			l := c.Cfg.Host.TempLimit
			cpu.limit = &l
		case isRaspberryPi(root):
			l := float64(piLimit)
			cpu.limit = &l
		}
	}

	for _, ch := range chips {
		if ch.name != "nvme" && ch.name != "drivetemp" {
			continue
		}
		v, ok := milli(filepath.Join(ch.dir, "temp1_input"))
		if !ok {
			continue
		}
		s := snapshot.Sensor{Name: driveName(ch), C: v}
		if l, ok := milli(filepath.Join(ch.dir, "temp1_crit")); ok && l > 0 {
			s.LimitC = &l
		}
		drives = append(drives, s)
	}
	sort.Slice(drives, func(i, j int) bool { return drives[i].Name < drives[j].Name })
	return cpu, drives
}

type hwmonChip struct{ dir, name string }

// hwmonChips lists /sys/class/hwmon in a steady order.
func hwmonChips(root string) []hwmonChip {
	dirs, _ := filepath.Glob(filepath.Join(root, "/sys/class/hwmon/hwmon*"))
	sort.Slice(dirs, func(i, j int) bool { return hwmonIndex(dirs[i]) < hwmonIndex(dirs[j]) })
	var out []hwmonChip
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "name"))
		if err != nil {
			continue
		}
		out = append(out, hwmonChip{dir: d, name: strings.TrimSpace(string(b))})
	}
	return out
}

func hwmonIndex(dir string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "hwmon"))
	return n
}

func cpuFromChips(chips []hwmonChip) *reading {
	for _, want := range cpuChips {
		for _, ch := range chips {
			if ch.name != want {
				continue
			}
			input := "temp1"
			labels, _ := filepath.Glob(filepath.Join(ch.dir, "temp*_label"))
			sort.Strings(labels)
		pick:
			for _, wantLabel := range cpuLabels {
				for _, l := range labels {
					if b, err := os.ReadFile(l); err == nil && strings.TrimSpace(string(b)) == wantLabel {
						input = strings.TrimSuffix(filepath.Base(l), "_label")
						break pick
					}
				}
			}
			if v, ok := milli(filepath.Join(ch.dir, input+"_input")); ok {
				return &reading{c: v, limit: limitBeside(filepath.Join(ch.dir, input+"_input")), sensor: ch.name}
			}
		}
	}
	return nil
}

func cpuFromZones(root string) *reading {
	zones, _ := filepath.Glob(filepath.Join(root, "/sys/class/thermal/thermal_zone*"))
	sort.Strings(zones)
	typeOf := func(z string) string {
		b, _ := os.ReadFile(filepath.Join(z, "type"))
		return strings.TrimSpace(string(b))
	}
	pick := ""
	for _, want := range cpuZones {
		for _, z := range zones {
			if pick == "" && typeOf(z) == want {
				pick = z
			}
		}
	}
	if pick == "" { // an unnamed first zone is the CPU on most single-zone boards
		pick = filepath.Join(root, "/sys/class/thermal/thermal_zone0")
	}
	v, ok := milli(filepath.Join(pick, "temp"))
	if !ok {
		return nil
	}
	return &reading{c: v, limit: limitBeside(filepath.Join(pick, "temp")), sensor: typeOf(pick)}
}

// limitBeside finds the limit a sensor states for itself: tempN_crit beside a
// hwmon input, or the critical trip point of a thermal zone.
func limitBeside(file string) *float64 {
	dir, base := filepath.Dir(file), filepath.Base(file)
	if n, ok := strings.CutSuffix(base, "_input"); ok {
		if l, ok := milli(filepath.Join(dir, n+"_crit")); ok && l > 0 {
			return &l
		}
		return nil
	}
	if base != "temp" {
		return nil
	}
	types, _ := filepath.Glob(filepath.Join(dir, "trip_point_*_type"))
	for _, t := range types {
		if b, err := os.ReadFile(t); err == nil && strings.TrimSpace(string(b)) == "critical" {
			if l, ok := milli(strings.TrimSuffix(t, "_type") + "_temp"); ok && l > 0 {
				return &l
			}
		}
	}
	return nil
}

// driveName names a drive's sensor after its device: nvme0, sda.
func driveName(ch hwmonChip) string {
	if blocks, _ := filepath.Glob(filepath.Join(ch.dir, "device", "block", "*")); len(blocks) > 0 {
		return filepath.Base(blocks[0]) // a SATA drive: its block device
	}
	if target, err := filepath.EvalSymlinks(filepath.Join(ch.dir, "device")); err == nil {
		if b := filepath.Base(target); strings.HasPrefix(b, "nvme") {
			return b
		}
	}
	return ch.name + strings.TrimPrefix(filepath.Base(ch.dir), "hwmon")
}

func isRaspberryPi(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "/sys/firmware/devicetree/base/model"))
	return err == nil && strings.Contains(string(b), "Raspberry Pi")
}

// milli reads a file of millidegrees Celsius.
func milli(p string) (float64, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || v < -100_000 || v > 250_000 {
		return 0, false
	}
	return v / 1000, true
}

// mountInfo is what /proc/self/mountinfo says about one mount point.
type mountInfo struct{ fs, source string }

// readMounts maps each mount point to its filesystem and its source. A later
// line for the same point wins, as the later mount covers the earlier one.
func readMounts(root string) map[string]mountInfo {
	b, err := os.ReadFile(filepath.Join(root, "/proc/self/mountinfo"))
	if err != nil {
		return nil
	}
	out := map[string]mountInfo{}
	for _, line := range strings.Split(string(b), "\n") {
		// 36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
		before, after, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(before), strings.Fields(after)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		out[unescapeMount(f[4])] = mountInfo{fs: g[0], source: g[1]}
	}
	return out
}

// unescapeMount undoes the octal escapes the kernel writes for spaces and the like.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
