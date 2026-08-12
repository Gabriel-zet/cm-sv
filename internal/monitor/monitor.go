package monitor

import (
	"bufio"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CameraReachable testa conectividade TCP com a câmera (porta RTSP), sem abrir um stream, para não interferir na gravação em andamento.
func CameraReachable(rtspURL string) bool {
	u, err := url.Parse(rtspURL)
	if err != nil {
		return false
	}
	host := u.Host
	if u.Port() == "" {
		host = host + ":554"
	}
	conn, err := net.DialTimeout("tcp", host, 3*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

/*
MemoryUsage lê /proc/meminfo e retorna o percentual de RAM em uso.
MemAvailable é usado (em vez de MemFree) por ser a estimativa mais precisa
do kernel sobre memória realmente disponível para novos processos.
*/
type MemoryUsage struct {
	Available  bool    `json:"available"`
	UsedPct    float64 `json:"used_pct,omitempty"`
	TotalBytes uint64  `json:"total_bytes,omitempty"`
	UsedBytes  uint64  `json:"used_bytes,omitempty"`
}

func GetMemoryUsage() MemoryUsage {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return MemoryUsage{Available: false}
	}
	defer f.Close()

	var totalKB, availKB uint64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			availKB, _ = strconv.ParseUint(fields[1], 10, 64)
		}
	}
	if totalKB == 0 {
		return MemoryUsage{Available: false}
	}
	usedKB := totalKB - availKB
	return MemoryUsage{
		Available:  true,
		UsedPct:    float64(usedKB) / float64(totalKB) * 100,
		TotalBytes: totalKB * 1024,
		UsedBytes:  usedKB * 1024,
	}
}

// CPUUsage é o percentual de uso de CPU desde a última leitura.
type CPUUsage struct {
	Available bool    `json:"available"`
	UsedPct   float64 `json:"used_pct,omitempty"`
}

/*
cpuSample guarda os contadores acumulados de /proc/stat (linha "cpu ")
entre chamadas, para calcular o percentual de uso no intervalo decorrido —
os valores de /proc/stat são acumulados desde o boot, não instantâneos.
*/
type cpuSample struct {
	idle  uint64
	total uint64
}

var (
	lastCPUSample   cpuSample
	lastCPUSampleOK bool
	cpuMu           sync.Mutex
)

func readCPUSample() (cpuSample, bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuSample{}, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if !scanner.Scan() {
		return cpuSample{}, false
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 8 || fields[0] != "cpu" {
		return cpuSample{}, false
	}

	var values []uint64
	for _, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return cpuSample{}, false
		}
		values = append(values, v)
	}

	var total uint64
	for _, v := range values {
		total += v
	}
	// campo índice 3 (o 4º valor) é "idle" na ordem padrão do /proc/stat
	idle := values[3]

	return cpuSample{idle: idle, total: total}, true
}

/*
GetCPUUsage retorna o percentual de uso de CPU desde a chamada anterior.
Na primeira chamada após o processo iniciar, não há amostra anterior para
comparar, então retorna indisponível — a partir da segunda chamada em
diante (poll do dashboard a cada 5s) o valor fica disponível normalmente.
*/
func GetCPUUsage() CPUUsage {
	sample, ok := readCPUSample()
	if !ok {
		return CPUUsage{Available: false}
	}

	cpuMu.Lock()
	defer cpuMu.Unlock()

	if !lastCPUSampleOK {
		lastCPUSample = sample
		lastCPUSampleOK = true
		return CPUUsage{Available: false}
	}

	totalDelta := sample.total - lastCPUSample.total
	idleDelta := sample.idle - lastCPUSample.idle
	lastCPUSample = sample

	if totalDelta == 0 {
		return CPUUsage{Available: false}
	}
	usedPct := float64(totalDelta-idleDelta) / float64(totalDelta) * 100
	return CPUUsage{Available: true, UsedPct: usedPct}
}
