package collect

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gallowforge/vesper/internal/config"
	"github.com/gallowforge/vesper/internal/snapshot"
)

// procOf lays out the /proc files every host has: cpus cores, memory in GiB.
func procOf(t *testing.T, cpus, memGiB int, kernel, os string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "proc/loadavg", "1.20 0.80 0.60 2/900 4242\n", 0o644)
	write(t, root, "proc/uptime", "86400.00 1000000.00\n", 0o644)
	write(t, root, "proc/meminfo", fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n", memGiB<<20, memGiB<<19), 0o644)
	var stat strings.Builder
	fmt.Fprintf(&stat, "cpu  %d 0 %d %d 0 0 0 0 0 0\n", 100*cpus, 100*cpus, 800*cpus)
	for i := 0; i < cpus; i++ {
		fmt.Fprintf(&stat, "cpu%d 100 0 100 800 0 0 0 0 0 0\n", i)
	}
	stat.WriteString("intr 1 2 3\nctxt 99\nbtime 1773000000\nprocesses 4242\nsoftirq 1 2 3\n")
	write(t, root, "proc/stat", stat.String(), 0o644)
	write(t, root, "proc/sys/kernel/osrelease", kernel+"\n", 0o644)
	write(t, root, "etc/os-release", "NAME=x\nPRETTY_NAME=\""+os+"\"\n", 0o644)
	return root
}

// hostOf reads the host block of a fixture root under the given [host] keys.
func hostOf(t *testing.T, root, hostKeys string) (snapshot.Host, error) {
	t.Helper()
	return collectorOf(t, root, hostKeys).readHost(context.Background(), now)
}

func collectorOf(t *testing.T, root, hostKeys string) *Collector {
	t.Helper()
	if !strings.Contains(hostKeys, "mounts") {
		hostKeys += "\nmounts ="
	}
	cfg, err := config.FromINI(mustINI(t, "[docker]\nenabled = false\n[host]\n"+hostKeys+"\n[service:x]\nunit = x.service\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.StatePath = filepath.Join(t.TempDir(), "state.json")
	var calls []string
	c := New(cfg)
	c.Root, c.Cmd, c.Log = root, fakeCmd(&calls), log.New(io.Discard, "", 0)
	return c
}

func chip(t *testing.T, root string, n int, name string, files map[string]string) {
	t.Helper()
	dir := fmt.Sprintf("sys/class/hwmon/hwmon%d/", n)
	write(t, root, dir+"name", name+"\n", 0o644)
	for f, v := range files {
		write(t, root, dir+f, v+"\n", 0o644)
	}
}

func deg(p *float64) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprint(*p)
}

// An AMD desktop board: the CPU is on k10temp, which states no limit, and two
// NVMe drives each state their own.
func TestTempsAMDAndNVMe(t *testing.T) {
	root := procOf(t, 16, 32, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	chip(t, root, 0, "nvme", map[string]string{"temp1_input": "41850", "temp1_crit": "84850", "temp1_label": "Composite"})
	chip(t, root, 1, "acpitz", map[string]string{"temp1_input": "16800"})
	chip(t, root, 2, "k10temp", map[string]string{"temp1_input": "47250", "temp1_label": "Tctl", "temp3_input": "39000", "temp3_label": "Tccd1"})
	chip(t, root, 3, "nvme", map[string]string{"temp1_input": "36850", "temp1_crit": "89850"})
	chip(t, root, 10, "drivetemp", map[string]string{"temp1_input": "31000"})
	// a wrong first zone must not win over the chip
	write(t, root, "sys/class/thermal/thermal_zone0/type", "acpitz\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone0/temp", "16800\n", 0o644)

	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.CPUs != 16 || h.MemTotal != 32<<30 || h.SwapTotal != 0 {
		t.Errorf("16 threads and 32 GiB: %+v", h)
	}
	if deg(h.TempC) != "47.25" || h.TempSensor != "k10temp" || h.TempLimitC != nil {
		t.Errorf("cpu: %s from %q, limit %s", deg(h.TempC), h.TempSensor, deg(h.TempLimitC))
	}
	if len(h.Sensors) != 3 {
		t.Fatalf("two NVMe drives and one SATA drive: %+v", h.Sensors)
	}
	got := ""
	for _, s := range h.Sensors {
		got += fmt.Sprintf("%s=%v/%s ", s.Name, s.C, deg(s.LimitC))
	}
	if got != "drivetemp10=31/none nvme0=41.85/84.85 nvme3=36.85/89.85 " {
		t.Errorf("drives: %s", got)
	}

	// no stated limit: the temperature is shown and never judged
	s := &snapshot.Snapshot{Host: h}
	hot := 99.0
	s.Host.TempC = &hot
	snapshot.Finalize(s, now)
	for _, a := range s.Status.Attention {
		if a.Area == "host" && strings.Contains(a.Title, "CPU") {
			t.Errorf("a CPU without a stated limit must not raise an item: %+v", a)
		}
	}
}

// An Intel board: coretemp carries the package and every core, and states the
// limit beside each input. The package is picked by its label, not its number.
func TestTempsIntelPackageByLabel(t *testing.T) {
	root := procOf(t, 8, 16, "6.8.0-90-generic", "Ubuntu 24.04.3 LTS")
	chip(t, root, 0, "coretemp", map[string]string{
		"temp2_input": "61000", "temp2_label": "Core 0", "temp2_crit": "100000",
		"temp4_input": "44000", "temp4_label": "Package id 0", "temp4_crit": "100000",
	})
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if deg(h.TempC) != "44" || deg(h.TempLimitC) != "100" || h.TempSensor != "coretemp" {
		t.Errorf("package 44 against 100: %s against %s from %q", deg(h.TempC), deg(h.TempLimitC), h.TempSensor)
	}

	// [host] temp_limit wins over what the sensor states
	h, _ = hostOf(t, root, "temp_limit = 90")
	if deg(h.TempLimitC) != "90" {
		t.Errorf("temp_limit: %s", deg(h.TempLimitC))
	}
}

// No hwmon chip for the CPU: the thermal zone of the right type is read, with
// its critical trip point as the limit.
func TestTempsThermalZone(t *testing.T) {
	root := procOf(t, 4, 8, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	write(t, root, "sys/class/thermal/thermal_zone0/type", "acpitz\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone0/temp", "27800\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/type", "x86_pkg_temp\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/temp", "58000\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_0_type", "passive\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_0_temp", "95000\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_1_type", "critical\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_1_temp", "105000\n", 0o644)
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if deg(h.TempC) != "58" || deg(h.TempLimitC) != "105" || h.TempSensor != "x86_pkg_temp" {
		t.Errorf("zone 1: %s against %s from %q", deg(h.TempC), deg(h.TempLimitC), h.TempSensor)
	}
}

// A virtual machine or a container has no sensor at all. That is not an
// error and not a blind spot: there is simply no temperature.
func TestNoSensorsIsNotAnError(t *testing.T) {
	root := procOf(t, 2, 4, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatalf("a host without sensors read with an error: %v", err)
	}
	if h.TempC != nil || h.TempLimitC != nil || len(h.Sensors) != 0 || h.Throttled != nil || h.WritesGiBd != nil {
		t.Errorf("nothing to show: %+v", h)
	}
	s := &snapshot.Snapshot{Host: h}
	snapshot.Finalize(s, now)
	if s.Host.Level != snapshot.OK || len(s.Status.Attention) != 0 {
		t.Errorf("level %s, %+v", s.Host.Level, s.Status.Attention)
	}
}

// A Raspberry Pi stays a supported machine: its own kernel string, the SoC
// sensor, the firmware's throttle flags through vcgencmd, and the 85 °C at
// which that firmware throttles as the limit, though no file states it.
func TestRaspberryPi(t *testing.T) {
	root := procOf(t, 4, 8, "6.12.47+rpt-rpi-2712", "Debian GNU/Linux 12 (bookworm)")
	write(t, root, "sys/firmware/devicetree/base/model", "Raspberry Pi 5 Model B Rev 1.0\x00", 0o644)
	chip(t, root, 0, "cpu_thermal", map[string]string{"temp1_input": "81200"})
	chip(t, root, 1, "rp1_adc", map[string]string{"temp1_input": "55000"})
	write(t, root, "sys/class/thermal/thermal_zone0/type", "cpu-thermal\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone0/temp", "81200\n", 0o644)
	write(t, root, "sys/block/sda/stat", "1 2 3 4 5 6 7000 8 9 10 11\n", 0o644)

	for _, keys := range []string{
		"throttle_cmd = vcgencmd get_throttled\nwrite_device = sda",                                                    // sensors found by themselves
		"throttle_cmd = vcgencmd get_throttled\nwrite_device = sda\ntemp_file = /sys/class/thermal/thermal_zone0/temp", // the path a 2.x config may name
	} {
		h, err := hostOf(t, root, keys)
		if err != nil {
			t.Fatal(err)
		}
		if h.Kernel != "6.12.47+rpt-rpi-2712" || h.CPUs != 4 || h.MemTotal != 8<<30 {
			t.Errorf("facts: %+v", h)
		}
		if deg(h.TempC) != "81.2" || deg(h.TempLimitC) != "85" {
			t.Errorf("81.2 against the firmware's 85: %s against %s", deg(h.TempC), deg(h.TempLimitC))
		}
		if h.Throttled == nil || *h.Throttled != "0x0" || h.WriteDevice != "sda" {
			t.Errorf("throttle flags and write device: %+v", h)
		}
		s := &snapshot.Snapshot{Host: h}
		snapshot.Finalize(s, now)
		if s.Host.Level != snapshot.Warn || len(s.Status.Attention) != 1 {
			t.Errorf("within 5 °C of the limit is a warning, as it was at 80 °C in 2.x: %s %+v", s.Host.Level, s.Status.Attention)
		}
	}
}

// Disks: every filesystem type reads the same way through statfs. Two mount
// points of one device (btrfs subvolumes) are one disk, while two ZFS
// datasets, which each have their own space, stay two.
func TestDisksManyFilesystems(t *testing.T) {
	root := procOf(t, 16, 64, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	for _, d := range []string{"home", "var/lib/docker", "boot", "srv/media", "tank/data", "tank/photos"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	write(t, root, "proc/self/mountinfo", `22 1 0:20 /@ / rw,noatime shared:1 - btrfs /dev/nvme0n1p2 rw,ssd,subvol=/@
23 22 0:20 /@home /home rw,noatime shared:2 - btrfs /dev/nvme0n1p2 rw,ssd,subvol=/@home
24 22 0:20 /@docker /var/lib/docker rw,noatime shared:3 - btrfs /dev/nvme0n1p2 rw,ssd,subvol=/@docker
25 22 259:1 / /boot rw,relatime shared:4 - ext4 /dev/nvme0n1p1 rw
26 22 8:1 / /srv/media rw,relatime shared:5 - xfs /dev/sda1 rw,attr2
27 22 0:40 / /tank/data rw,xattr shared:6 - zfs tank/data rw,xattr,posixacl
28 22 0:41 / /tank/photos rw,xattr shared:7 - zfs tank/photos rw,xattr,posixacl
30 22 0:5 / /proc rw - proc proc rw
`, 0o644)
	h, err := hostOf(t, root, "mounts = / /home /var/lib/docker /boot /srv/media /tank/data /tank/photos")
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, d := range h.Disks {
		got += d.Mount + ":" + d.FS + " "
		if d.Size <= 0 || d.Used < 0 || d.Used > d.Size {
			t.Errorf("sizes of %s: %+v", d.Mount, d)
		}
	}
	if got != "/:btrfs /boot:ext4 /srv/media:xfs /tank/data:zfs /tank/photos:zfs " {
		t.Errorf("disks: %s", got)
	}

	// a configured mount that is not there is said, not skipped in silence
	if _, err := hostOf(t, root, "mounts = / /mnt/gone"); err == nil || !strings.Contains(err.Error(), "statfs /mnt/gone") {
		t.Errorf("a missing mount should be reported: %v", err)
	}
}

func TestMountInfoEscapes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/self/mountinfo", "29 22 8:17 / /mnt/usb\\040drive rw shared:8 - vfat /dev/sdb1 rw\nnot a mount line\n31 22 0:9 / /a rw - tmpfs tmpfs rw\n31 22 8:2 / /a rw - ext4 /dev/sdc1 rw\n", 0o644)
	m := readMounts(root)
	if m["/mnt/usb drive"] != (mountInfo{"vfat", "/dev/sdb1"}) || m["/a"].fs != "ext4" || len(m) != 2 {
		t.Errorf("mounts: %+v", m)
	}
	if readMounts(t.TempDir()) != nil {
		t.Error("no mountinfo is no information, not an error")
	}
}

// 128 threads and 1 TiB: the counters are 64-bit and the count is the number
// of cpuN lines, whatever else /proc/stat holds.
func TestManyCores(t *testing.T) {
	root := procOf(t, 128, 1024, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.CPUs != 128 || h.MemTotal != 1<<40 || h.MemAvail != 1<<39 {
		t.Errorf("%d cpus, %d bytes", h.CPUs, h.MemTotal)
	}

	// the CPU share is one figure for the whole machine, whatever the count
	var stat strings.Builder
	fmt.Fprintf(&stat, "cpu  %d 0 %d %d 0 0 0 0 0 0\n", 100*128+3000, 100*128+1000, 800*128+12000)
	for i := 0; i < 128; i++ {
		stat.WriteString(fmt.Sprintf("cpu%d 1 0 1 8 0 0 0 0 0 0\n", i))
	}
	c := collectorOf(t, root, "")
	if _, err := c.readHost(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	write(t, root, "proc/stat", stat.String(), 0o644)
	h, _ = c.readHost(context.Background(), now)
	if h.CPUPct == nil || *h.CPUPct != 25 {
		t.Errorf("4000 busy of 16000 ticks is 25%%: %v", h.CPUPct)
	}
}
