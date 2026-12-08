package system

import (
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

// prevState stores accumulated counters from the previous sample. Rates are
// computed from the difference between two readings; only mutated by Start's goroutine.
type prevState struct {
	ok        bool
	at        time.Time
	cpuTotal  cpuTime
	cpuCore   map[int]cpuTime
	netRx     uint64
	netTx     uint64
	diskRead  uint64
	diskWrite uint64
}

// cpuTime holds accumulated kernel times: total and idle (idle + iowait).
type cpuTime struct {
	total float64
	idle  float64
}

func timeFrom(t cpu.TimesStat) cpuTime {
	// Linux already includes guest in user; without subtracting, usage could exceed 100%.
	total := t.Total() - t.Guest - t.GuestNice
	return cpuTime{total: total, idle: t.Idle + t.Iowait}
}

// usage returns the busy percentage between two accumulated readings.
// With a zero previous reading, it returns the average since boot.
func usage(curr, prev cpuTime) float64 {
	dt := curr.total - prev.total
	if dt <= 0 {
		return 0
	}
	p := (dt - (curr.idle - prev.idle)) / dt * 100
	return min(max(p, 0), 100)
}

// rate returns units per second between two readings. A counter that decreased
// (interface or k6 restart) yields 0 instead of a negative spike.
func rate(curr, prev uint64, dt float64) float64 {
	if dt <= 0 || curr < prev {
		return 0
	}
	return float64(curr-prev) / dt
}

func (m *Monitor) collectCPU(s *Sample) error {
	tot, err := cpu.Times(false)
	if err != nil {
		return err
	}
	cores, err := cpu.Times(true)
	if err != nil {
		return err
	}
	if len(tot) == 0 {
		return errors.New("sem linha de CPU total")
	}

	c := CPU{Cores: []Core{}}
	currTotal := timeFrom(tot[0])
	c.Total = usage(currTotal, m.prev.cpuTotal)
	m.prev.cpuTotal = currTotal

	next := map[int]cpuTime{}
	byID := map[int]float64{}
	for _, t := range cores {
		// Offline cores disappear from /proc/stat, so the ID comes from the name (cpuN), not position.
		id, err := strconv.Atoi(strings.TrimPrefix(t.CPU, "cpu"))
		if err != nil {
			continue
		}
		curr := timeFrom(t)
		p := usage(curr, m.prev.cpuCore[id])
		next[id] = curr
		byID[id] = p
		c.Cores = append(c.Cores, Core{ID: id, Percent: p})
	}
	m.prev.cpuCore = next
	sort.Slice(c.Cores, func(i, j int) bool { return c.Cores[i].ID < c.Cores[j].ID })

	c.System = groupAverage(m.groups.system, byID)
	c.Target = groupAverage(m.groups.target, byID)
	c.Generator = groupAverage(m.groups.generator, byID)
	s.CPU = c
	return nil
}

func (m *Monitor) collectMemory(s *Sample) error {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return err
	}
	sw, err := mem.SwapMemory()
	if err != nil {
		return err
	}
	s.Memory = Memory{
		Total:     vm.Total,
		Used:      vm.Used,
		Available: vm.Available,
		Percent:   vm.UsedPercent,
		Swap:      Swap{Total: sw.Total, Used: sw.Used, Percent: sw.UsedPercent},
	}
	return nil
}

func (m *Monitor) collectDisk(s *Sample) error {
	if m.cfg.DataDir == "" {
		return nil
	}
	u, err := disk.Usage(m.cfg.DataDir)
	if err != nil {
		return err
	}
	d := Disk{
		Path:    m.cfg.DataDir,
		Device:  m.diskDev,
		Total:   u.Total,
		Used:    u.Used,
		Free:    u.Free,
		Percent: u.UsedPercent,
	}
	if m.diskDev != "" {
		io, err := disk.IOCounters(m.diskDev)
		if err != nil {
			s.Disk = d
			return err
		}
		if st, ok := io[m.diskDev]; ok {
			dt := s.At.Sub(m.prev.at).Seconds()
			if m.prev.ok {
				d.ReadBps = rate(st.ReadBytes, m.prev.diskRead, dt)
				d.WriteBps = rate(st.WriteBytes, m.prev.diskWrite, dt)
			}
			m.prev.diskRead = st.ReadBytes
			m.prev.diskWrite = st.WriteBytes
		}
	}
	s.Disk = d
	return nil
}

func (m *Monitor) collectNetwork(s *Sample) error {
	ifs, err := net.IOCounters(true)
	if err != nil {
		return err
	}
	var rx, tx uint64
	for _, i := range ifs {
		if i.Name == "lo" {
			continue
		}
		rx += i.BytesRecv
		tx += i.BytesSent
	}
	dt := s.At.Sub(m.prev.at).Seconds()
	n := Network{TotalRx: rx, TotalTx: tx}
	if m.prev.ok {
		n.RxBps = rate(rx, m.prev.netRx, dt)
		n.TxBps = rate(tx, m.prev.netTx, dt)
	}
	m.prev.netRx = rx
	m.prev.netTx = tx
	s.Network = n
	return nil
}

// collectHost reads load average and uptime. A failure in one does not zero the other.
func (m *Monitor) collectHost(s *Sample) error {
	var errs []error
	if l, err := load.Avg(); err != nil {
		errs = append(errs, err)
	} else {
		s.Load = [3]float64{l.Load1, l.Load5, l.Load15}
	}
	if up, err := host.Uptime(); err != nil {
		errs = append(errs, err)
	} else {
		s.UptimeSec = int64(up)
	}
	return errors.Join(errs...)
}

// readInfo reads static host metadata once. Unavailable fields remain empty.
func readInfo() Info {
	var i Info
	if h, err := host.Info(); err == nil {
		i.Hostname = h.Hostname
		i.OS = strings.TrimSpace(h.Platform + " " + h.PlatformVersion)
		i.Kernel = h.KernelVersion
	}
	if cpus, err := cpu.Info(); err == nil && len(cpus) > 0 {
		i.CPUModel = cpus[0].ModelName
	}
	if n, err := cpu.Counts(true); err == nil {
		i.Cores = n
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		i.TotalMemory = vm.Total
	}
	return i
}

// deviceFor finds the block device (e.g. "sda1", "dm-0") for the partition containing
// path, using the most specific mountpoint. Returns empty if not found.
func deviceFor(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	parts, err := disk.Partitions(true)
	if err != nil {
		return ""
	}
	dev, best := "", -1
	for _, p := range parts {
		if p.Device == "" || !mountContains(p.Mountpoint, abs) {
			continue
		}
		if len(p.Mountpoint) > best {
			best = len(p.Mountpoint)
			dev = p.Device
		}
	}
	if dev == "" {
		return ""
	}
	// /dev/mapper/* is a symlink to dm-N, the name used in /proc/diskstats.
	if real, err := filepath.EvalSymlinks(dev); err == nil {
		dev = real
	}
	name := filepath.Base(dev)
	// Without I/O counters (tmpfs, overlay) there is no rate to measure: return empty.
	io, err := disk.IOCounters(name)
	if err != nil {
		return ""
	}
	if _, ok := io[name]; !ok {
		return ""
	}
	return name
}

// mountContains reports whether path is inside mountpoint.
func mountContains(mountpoint, path string) bool {
	if mountpoint == "/" {
		return true
	}
	return path == mountpoint || strings.HasPrefix(path, mountpoint+"/")
}
